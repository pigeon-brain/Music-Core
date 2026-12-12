//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func localScanTestWrite(t *testing.T, root, relative string) {
	t.Helper()
	name := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(relative), 0600); err != nil {
		t.Fatal(err)
	}
}

func localScanTestOpen(t *testing.T, root string) *scanLocalRoot {
	t.Helper()
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	r, err := openLocalScanRoot(root, originalTestIdentity(t, canonical))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.close)
	return r
}

func TestLocalScanOrderReadOnlyAndLifetime(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"z.mp3", "B.FLAC", "album/z.mp3", "album/a.wav", "album/disc/song.m4a", "other/song.ogg", "ignore.txt"} {
		localScanTestWrite(t, root, name)
	}
	r := localScanTestOpen(t, root)
	want := []string{"B.FLAC", "z.mp3", "album/a.wav", "album/z.mp3", "album/disc/song.m4a", "other/song.ogg"}
	for pass := 0; pass < 2; pass++ {
		var seen []string
		var retained []*os.File
		err := r.walk(context.Background(), func(f scanLocalFile) error {
			seen = append(seen, f.Relative)
			retained = append(retained, f.File)
			content, err := io.ReadAll(f.File)
			if err != nil || string(content) != f.Relative {
				t.Fatalf("read %s: %q %v", f.Relative, content, err)
			}
			info, err := os.Stat(filepath.Join(root, filepath.FromSlash(f.Relative)))
			if err != nil {
				t.Fatal(err)
			}
			if f.Size != strconv.FormatInt(info.Size(), 10) || f.MtimeNS != strconv.FormatInt(info.ModTime().UnixNano(), 10) {
				t.Fatalf("wrong stat for %s: %+v", f.Relative, f)
			}
			if _, err := f.File.WriteAt([]byte("mutation"), 0); err == nil {
				t.Fatal("callback descriptor is writable")
			}
			return nil
		})
		if err != nil || !reflect.DeepEqual(seen, want) {
			t.Fatalf("walk order: %v; error: %v", seen, err)
		}
		for _, f := range retained {
			if _, err := f.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Fatalf("descriptor survives callback: %v", err)
			}
		}
	}
}

func TestLocalScanExcludesAllRelativeSymlinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	localScanTestWrite(t, root, "song.mp3")
	localScanTestWrite(t, root, "album/song.wav")
	localScanTestWrite(t, outside, "outside.mp3")
	for name, target := range map[string]string{
		"internal.mp3": "song.mp3", "external.mp3": filepath.Join(outside, "outside.mp3"),
		"dangling.mp3": "missing.mp3", "internal-dir": "album", "external-dir": outside,
	} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	r := localScanTestOpen(t, root)
	var seen []string
	if err := r.walk(context.Background(), func(f scanLocalFile) error {
		seen = append(seen, f.Relative)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"song.mp3", "album/song.wav"}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("symlink accepted: %v", seen)
	}
}

func TestLocalScanAllPythonExtensions(t *testing.T) {
	root := t.TempDir()
	want := []string{"00.flac", "01.mp3", "02.m4a", "03.mp4", "04.ogg", "05.opus", "06.wav", "07.aif", "08.aiff", "09.ape", "10.wv", "directory.mp3/song.MP3"}
	for _, name := range want {
		localScanTestWrite(t, root, name)
	}
	for _, name := range []string{"ignore.mp3.txt", "ignore", "ignore.m4b"} {
		localScanTestWrite(t, root, name)
	}
	// Python ignores a special entry if its extension is outside EXTENSIONS.
	if err := syscall.Mkfifo(filepath.Join(root, "ignore.fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	r := localScanTestOpen(t, root)
	var seen []string
	if err := r.walk(context.Background(), func(f scanLocalFile) error {
		seen = append(seen, f.Relative)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("extension contract: %v", seen)
	}
}

func TestLocalScanCanonicalRootSymlink(t *testing.T) {
	parent := t.TempDir()
	real := filepath.Join(parent, "real")
	localScanTestWrite(t, real, "song.mp3")
	link := filepath.Join(parent, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	r := localScanTestOpen(t, link)
	if err := r.walk(context.Background(), func(f scanLocalFile) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if err := r.validate(); !errors.Is(err, errOriginalUnavailable) {
		t.Fatalf("changed root symlink accepted: %v", err)
	}
}

func TestLocalScanRejectsRootReplacement(t *testing.T) {
	for _, stage := range []string{"before walk", "during walk"} {
		t.Run(stage, func(t *testing.T) {
			parent := t.TempDir()
			root := filepath.Join(parent, "root")
			localScanTestWrite(t, root, "song.mp3")
			r := localScanTestOpen(t, root)
			replace := func() {
				if err := os.Rename(root, filepath.Join(parent, "old")); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(root, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if stage == "before walk" {
				replace()
			}
			visits := 0
			err := r.walk(context.Background(), func(f scanLocalFile) error {
				visits++
				if stage == "during walk" {
					replace()
				}
				return nil
			})
			if !errors.Is(err, errOriginalUnavailable) || (stage == "before walk" && visits != 0) {
				t.Fatalf("root replacement: visits %d, error %v", visits, err)
			}
		})
	}
}

func TestLocalScanRejectsDirectorySwap(t *testing.T) {
	for _, during := range []bool{false, true} {
		t.Run(strconv.FormatBool(during), func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			localScanTestWrite(t, root, "trigger.mp3")
			localScanTestWrite(t, root, "album/a.mp3")
			localScanTestWrite(t, root, "album/b.mp3")
			localScanTestWrite(t, outside, "outside.mp3")
			r := localScanTestOpen(t, root)
			var seen []string
			err := r.walk(context.Background(), func(f scanLocalFile) error {
				seen = append(seen, f.Relative)
				if (!during && f.Relative == "trigger.mp3") || (during && f.Relative == "album/a.mp3") {
					if err := os.Rename(filepath.Join(root, "album"), filepath.Join(root, "old")); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(outside, filepath.Join(root, "album")); err != nil {
						t.Fatal(err)
					}
				}
				return nil
			})
			if !errors.Is(err, errOriginalUnavailable) {
				t.Fatalf("directory swap accepted: %v", err)
			}
			want := []string{"trigger.mp3"}
			if during {
				want = append(want, "album/a.mp3")
			}
			if !reflect.DeepEqual(seen, want) {
				t.Fatalf("visited swapped directory: %v", seen)
			}
		})
	}
}

func TestLocalScopedScanRejectsReplacementBeforePublication(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	localScanTestWrite(t, root, "album/disc/song.mp3")
	localScanTestWrite(t, root, "album/sibling.mp3")
	localScanTestWrite(t, outside, "outside.mp3")
	scan := localScanTestOpen(t, root)
	ctx := context.Background()
	if err := scan.selectScope(ctx, "album/disc"); err != nil {
		t.Fatal(err)
	}
	var seen []string
	if err := scan.walk(ctx, func(file scanLocalFile) error {
		seen = append(seen, file.Relative)
		return nil
	}); err != nil || !reflect.DeepEqual(seen, []string{"album/disc/song.mp3"}) {
		t.Fatal("walk did not stay inside the selected folder", seen, err)
	}
	target := filepath.Join(root, "album", "disc")
	if err := os.Rename(target, target+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, target); err != nil {
		t.Fatal(err)
	}
	if err := scan.validatePublication(); !errors.Is(err, errOriginalUnavailable) {
		t.Fatalf("publication accepted a replacement folder: %v", err)
	}
}

func TestLocalScanRejectsFileSwap(t *testing.T) {
	for _, kind := range []string{"symlink", "regular", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			localScanTestWrite(t, root, "a.mp3")
			localScanTestWrite(t, root, "z.mp3")
			r := localScanTestOpen(t, root)
			visits := 0
			err := r.walk(context.Background(), func(f scanLocalFile) error {
				visits++
				name := filepath.Join(root, "z.mp3")
				if err := os.Rename(name, filepath.Join(root, "old.mp3")); err != nil {
					t.Fatal(err)
				}
				var err error
				switch kind {
				case "symlink":
					err = os.Symlink("a.mp3", name)
				case "regular":
					err = os.WriteFile(name, []byte("replacement"), 0600)
				case "fifo":
					err = syscall.Mkfifo(name, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
				return nil
			})
			if !errors.Is(err, errOriginalUnavailable) || visits != 1 {
				t.Fatalf("file swap: visits %d, error %v", visits, err)
			}
		})
	}
}

func TestLocalScanSpecialAudioDoesNotBlock(t *testing.T) {
	root := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(root, "song.mp3"), 0600); err != nil {
		t.Fatal(err)
	}
	r := localScanTestOpen(t, root)
	done := make(chan error, 1)
	go func() {
		done <- r.walk(context.Background(), func(f scanLocalFile) error { return errors.New("special file reached visitor") })
	}()
	select {
	case err := <-done:
		if !errors.Is(err, errOriginalUnavailable) {
			t.Fatalf("special file must abort publication: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("FIFO scan blocked")
	}
}

func TestLocalScanRejectsSyntheticDevice(t *testing.T) {
	root := t.TempDir()
	// Linux null-device major/minor, created only within the synthetic tree.
	// Unprivileged CI may not grant CAP_MKNOD; FIFO coverage remains mandatory.
	if err := syscall.Mknod(filepath.Join(root, "device.mp3"), syscall.S_IFCHR|0600, 1<<8|3); err != nil {
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			t.Skip("synthetic device requires CAP_MKNOD")
		}
		t.Fatal(err)
	}
	r := localScanTestOpen(t, root)
	if err := r.walk(context.Background(), func(f scanLocalFile) error {
		t.Fatal("device reached metadata visitor")
		return nil
	}); !errors.Is(err, errOriginalUnavailable) {
		t.Fatalf("device entry accepted: %v", err)
	}
}

func TestLocalScanCancelCallbackErrorsAndNoDescriptorLeaks(t *testing.T) {
	root := t.TempDir()
	localScanTestWrite(t, root, "a/b/c/song.mp3")
	r := localScanTestOpen(t, root)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.walk(ctx, func(f scanLocalFile) error { t.Fatal("visited canceled scan"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	var retained *os.File
	if err := r.walk(ctx, func(f scanLocalFile) error { retained = f.File; cancel(); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("callback cancel: %v", err)
	}
	if _, err := retained.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("cancel leaked callback file: %v", err)
	}
	sentinel := errors.New("metadata failure")
	visit := func(f scanLocalFile) error { retained = f.File; return sentinel }
	if err := r.walk(context.Background(), visit); err != sentinel {
		t.Fatalf("callback error changed: %v", err)
	}
	countFDs := func() int {
		entries, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	before := countFDs()
	for i := 0; i < 20; i++ {
		if err := r.walk(context.Background(), visit); err != sentinel {
			t.Fatal(err)
		}
		if _, err := retained.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("error leaked callback file: %v", err)
		}
	}
	if after := countFDs(); after != before {
		t.Fatalf("descriptor leak: before %d after %d", before, after)
	}
	r.close()
	r.close()
	if err := r.validate(); !errors.Is(err, errOriginalUnavailable) {
		t.Fatalf("closed root accepted: %v", err)
	}
}
