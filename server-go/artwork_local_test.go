package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/webp"
)

// These tests exercise the actual Linux descriptor-based local loader. They do
// not exercise artworkDocument's DB/auth revalidation or HTTP response handling.
// Reflecting stat fields keeps this test file compilable on non-Linux hosts.
func artworkLocalFixture(t *testing.T, nested bool, audio []byte) (mediaAsset, string) {
	t.Helper()
	if !transcodeSupported {
		t.Skip("local artwork descriptors require Linux")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	relative := "synthetic.flac"
	if nested {
		if err := os.Mkdir(filepath.Join(root, "album"), 0700); err != nil {
			t.Fatal(err)
		}
		relative = "album/synthetic.flac"
	}
	path := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.WriteFile(path, audio, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	stat := reflect.Indirect(reflect.ValueOf(rootInfo.Sys()))
	dev, ino := stat.FieldByName("Dev"), stat.FieldByName("Ino")
	if !dev.IsValid() || !ino.IsValid() {
		t.Fatal("native root identity fields unavailable")
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	identity, err := originalRootIdentity(root, string(mounts), dev.Uint(), ino.Uint())
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(audio)
	return mediaAsset{ID: "synthetic-artwork-local", Library: "synthetic-library", Relative: relative,
		Root: root, Identity: identity, Status: "available", LibraryStatus: "ready", Size: strconv.FormatInt(info.Size(), 10),
		Mtime: strconv.FormatInt(info.ModTime().UnixNano(), 10), Revision: hex.EncodeToString(hash[:])}, filepath.Dir(path)
}

func artworkLocalPNG(t *testing.T, marker byte) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			img.SetRGBA(x, y, color.RGBA{R: marker, G: 31, B: 73, A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func artworkLocalWrite(t *testing.T, path string, data []byte) os.FileInfo {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func artworkLocalOpen(t *testing.T, asset mediaAsset, offline bool, size int) *artworkLocal {
	t.Helper()
	local, err := openArtworkLocal(context.Background(), asset, offline, size)
	if err != nil {
		t.Fatalf("local artwork open failed: %T", err)
	}
	t.Cleanup(local.close)
	return local
}

func artworkLocalExpect(t *testing.T, local *artworkLocal, expected []byte) {
	t.Helper()
	art, err := local.load(context.Background())
	if err != nil {
		t.Fatalf("local artwork load failed: %T", err)
	}
	if !bytes.Equal(art.data, expected) {
		t.Fatalf("local artwork selected wrong bytes: got %d, want %d", len(art.data), len(expected))
	}
	if len(expected) == 0 {
		if art.mime != "" {
			t.Fatal("empty artwork retained MIME")
		}
	} else if art.mime != "image/png" {
		t.Fatalf("unexpected artwork MIME: %s", art.mime)
	}
}

func artworkLocalStatus(t *testing.T, err error, status int) {
	t.Helper()
	var core *coreHTTPError
	var media *mediaFailure
	actual := 0
	if errors.As(err, &core) {
		actual = core.Status
	} else if errors.As(err, &media) {
		actual = media.status
	}
	if actual != status {
		t.Fatalf("local artwork error status: got %d, want %d (%T)", actual, status, err)
	}
}

func TestArtworkLocalFolderPriorityLinux(t *testing.T) {
	asset, folder := artworkLocalFixture(t, false, []byte("WXYZ"))
	// Independent transcription of Python's stem-major, extension-minor order.
	names := []string{"front.jpg", "front.jpeg", "front.png", "front.webp", "cover.jpg", "cover.jpeg", "cover.png", "cover.webp", "folder.jpg", "folder.jpeg", "folder.png", "folder.webp"}
	images := make([][]byte, len(names))
	infos := make([]os.FileInfo, len(names))
	for i, name := range names {
		images[i] = artworkLocalPNG(t, byte(i+1))
		infos[i] = artworkLocalWrite(t, filepath.Join(folder, name), images[i])
	}
	artworkLocalWrite(t, filepath.Join(folder, "poster.png"), artworkLocalPNG(t, 99))
	artworkLocalWrite(t, filepath.Join(folder, "front.png.backup"), artworkLocalPNG(t, 100))
	audioPath := filepath.Join(asset.Root, asset.Relative)
	audioInfo, err := os.Stat(audioPath)
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range names {
		t.Run(name, func(t *testing.T) {
			local := artworkLocalOpen(t, asset, false, 0)
			artworkLocalExpect(t, local, images[i])
			local.close()
			current, err := os.Stat(filepath.Join(folder, name))
			if err != nil {
				t.Fatal(err)
			}
			unchanged, err := os.ReadFile(filepath.Join(folder, name))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(unchanged, images[i]) || current.Size() != infos[i].Size() || !current.ModTime().Equal(infos[i].ModTime()) {
				t.Fatal("source cover was modified")
			}
			if err := os.Remove(filepath.Join(folder, name)); err != nil {
				t.Fatal(err)
			}
		})
	}
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 0), nil)
	audio, err := os.ReadFile(audioPath)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(audioPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(audio, []byte("WXYZ")) || !after.ModTime().Equal(audioInfo.ModTime()) || after.Size() != audioInfo.Size() {
		t.Fatal("original audio was modified")
	}
}

func TestArtworkLocalCaseAndInvalidMagicLinux(t *testing.T) {
	asset, folder := artworkLocalFixture(t, false, []byte("WXYZ"))
	artworkLocalWrite(t, filepath.Join(folder, "FRONT.JPG"), []byte("GIF89a unsupported magic"))
	wanted := artworkLocalPNG(t, 21)
	artworkLocalWrite(t, filepath.Join(folder, "FrOnT.PnG"), wanted)
	artworkLocalWrite(t, filepath.Join(folder, "cover.jpg"), artworkLocalPNG(t, 22))
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 384), wanted)
	// For colliding case variants, derive the expected last entry from the same
	// native directory iteration order Python uses, not os.ReadDir's sorting.
	other := artworkLocalPNG(t, 23)
	artworkLocalWrite(t, filepath.Join(folder, "front.png"), other)
	directory, err := os.Open(folder)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := directory.ReadDir(-1)
	directory.Close()
	if err != nil {
		t.Fatal(err)
	}
	last := ""
	for _, entry := range entries {
		if strings.ToLower(entry.Name()) == "front.png" {
			last = entry.Name()
		}
	}
	expected, err := os.ReadFile(filepath.Join(folder, last))
	if err != nil {
		t.Fatal(err)
	}
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 384), expected)
}

func TestArtworkLocalPrefersHigherResolutionFolderLinux(t *testing.T) {
	if !transcodeSupported {
		t.Skip("local artwork descriptors require Linux")
	}
	embedded, folderArt := artworkLocalPNG(t, 31), artworkLocalPNG(t, 32)
	frame := lyricsEmbeddedTestFrame("APIC", append([]byte("\x03wrong/mime\x00\x03synthetic\x00"), embedded...))
	audio := lyricsEmbeddedTestID3(frame)
	// Actual MPEG headers keep this synthetic fixture representative of a real
	// ID3-tagged audio file; no decoder is involved in local selection.
	mpeg := append([]byte{255, 251, 144, 100}, make([]byte, 413)...)
	audio = append(audio, bytes.Repeat(mpeg, 16)...)
	asset, folder := artworkLocalFixture(t, false, audio)
	artworkLocalWrite(t, filepath.Join(folder, "front.jpg"), folderArt)
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 0), embedded)
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewRGBA(image.Rect(0, 0, 3000, 3000))); err != nil {
		t.Fatal(err)
	}
	artworkLocalWrite(t, filepath.Join(folder, "back.png"), original.Bytes())
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 0), embedded)
	artworkLocalWrite(t, filepath.Join(folder, "cover.png"), original.Bytes())
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 0), original.Bytes())
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 384), original.Bytes())
	t.Run("render selected folder image as 384px WebP", func(t *testing.T) {
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			t.Skip("requires FFmpeg")
		}
		ctx := context.Background()
		local := artworkLocalOpen(t, asset, false, 384)
		runtime := newArtworkRuntime("", 0, artworkResize)
		thumbnail, err := runtime.get(ctx, local.key, 384, 0, local.load)
		if err != nil || thumbnail.mime != "image/webp" {
			t.Fatalf("folder thumbnail render failed: %v", err)
		}
		config, err := webp.DecodeConfig(bytes.NewReader(thumbnail.data))
		if err != nil || config.Width != 384 || config.Height != 384 {
			t.Fatalf("expected 384px square thumbnail, got %dx%d: %v", config.Width, config.Height, err)
		}
	})
	after, err := os.ReadFile(filepath.Join(asset.Root, asset.Relative))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, audio) {
		t.Fatal("embedded artwork read rewrote audio tags")
	}
}

func TestArtworkLocalRejectsLinksAndSpecialFilesLinux(t *testing.T) {
	asset, folder := artworkLocalFixture(t, false, []byte("WXYZ"))
	outside := filepath.Join(t.TempDir(), "outside.png")
	artworkLocalWrite(t, outside, artworkLocalPNG(t, 41))
	inside := filepath.Join(folder, "not-a-candidate.png")
	artworkLocalWrite(t, inside, artworkLocalPNG(t, 42))
	links := map[string]string{"front.jpg": outside, "front.jpeg": inside}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(folder, name)); err != nil {
			t.Fatal(err)
		}
	}
	fifo := filepath.Join(folder, "front.png")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "mkfifo", "--", fifo).Run(); err != nil {
		t.Fatalf("synthetic FIFO creation failed: %T", err)
	}
	if err := os.Mkdir(filepath.Join(folder, "front.webp"), 0700); err != nil {
		t.Fatal(err)
	}
	wanted := artworkLocalPNG(t, 43)
	artworkLocalWrite(t, filepath.Join(folder, "cover.jpg"), wanted)
	type result struct {
		local *artworkLocal
		err   error
	}
	opened := make(chan result, 1)
	go func() {
		local, err := openArtworkLocal(context.Background(), asset, false, 0)
		opened <- result{local, err}
	}()
	select {
	case got := <-opened:
		if got.err != nil {
			t.Fatalf("safe fallback open failed: %T", got.err)
		}
		defer got.local.close()
		artworkLocalExpect(t, got.local, wanted)
	case <-time.After(2 * time.Second):
		// Opening the FIFO RDWR on Linux releases an accidentally blocking
		// reader, allowing cleanup even when this regression assertion fails.
		if unblock, err := os.OpenFile(fifo, os.O_RDWR, 0600); err == nil {
			unblock.Close()
		}
		select {
		case got := <-opened:
			if got.local != nil {
				got.local.close()
			}
		case <-time.After(time.Second):
		}
		t.Fatal("FIFO candidate blocked local artwork opening")
	}
	for name, target := range links {
		actual, err := os.Readlink(filepath.Join(folder, name))
		if err != nil || actual != target {
			t.Fatal("rejected symlink was changed")
		}
	}
	info, err := os.Lstat(fifo)
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatal("FIFO candidate was changed")
	}
	for _, relative := range []string{"front.jpg", "front.png", "front.webp", "../outside.flac"} {
		copy := asset
		copy.Relative = relative
		local, err := openArtworkLocal(context.Background(), copy, false, 0)
		if local != nil {
			local.close()
		}
		artworkLocalStatus(t, err, 409)
	}
}

func TestArtworkLocalNormalAndOfflineVersionLinux(t *testing.T) {
	asset, folder := artworkLocalFixture(t, false, []byte("WXYZ"))
	wanted := artworkLocalPNG(t, 51)
	artworkLocalWrite(t, filepath.Join(folder, "front.png"), wanted)
	artworkLocalExpect(t, artworkLocalOpen(t, asset, true, 0), wanted)
	path := filepath.Join(asset.Root, asset.Relative)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := info.ModTime().Add(3 * time.Second)
	if err := os.Chtimes(path, changed, changed); err != nil {
		t.Fatal(err)
	}
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 0), wanted)
	local, err := openArtworkLocal(context.Background(), asset, true, 0)
	if local != nil {
		local.close()
	}
	artworkLocalStatus(t, err, 409)
	// Size is independently checked even when recorded mtime is restored.
	artworkLocalWrite(t, path, []byte("WXYZ changed size"))
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 0), wanted)
	local, err = openArtworkLocal(context.Background(), asset, true, 0)
	if local != nil {
		local.close()
	}
	artworkLocalStatus(t, err, 409)
}

func TestArtworkLocalHeldParentAndFreshKeyLinux(t *testing.T) {
	asset, folder := artworkLocalFixture(t, true, []byte("WXYZ"))
	oldArt, newArt := artworkLocalPNG(t, 61), artworkLocalPNG(t, 62)
	artworkLocalWrite(t, filepath.Join(folder, "front.png"), oldArt)
	// A parent-directory cover must never be considered for a nested track.
	artworkLocalWrite(t, filepath.Join(asset.Root, "front.jpg"), artworkLocalPNG(t, 63))
	held := artworkLocalOpen(t, asset, false, 384)
	if err := os.Rename(folder, filepath.Join(asset.Root, "moved-album")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	artworkLocalWrite(t, filepath.Join(folder, "synthetic.flac"), []byte("WXYZ"))
	artworkLocalWrite(t, filepath.Join(folder, "front.png"), newArt)
	artworkLocalExpect(t, held, oldArt)
	fresh := artworkLocalOpen(t, asset, false, 384)
	if held.key == fresh.key {
		t.Fatal("fresh source key missed replaced parent/audio/cover")
	}
	artworkLocalExpect(t, fresh, newArt)
	if err := os.Remove(filepath.Join(folder, "front.png")); err != nil {
		t.Fatal(err)
	}
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 384), nil)
	// A relative symlink to an otherwise valid directory is still rejected.
	if err := os.Symlink("moved-album", filepath.Join(asset.Root, "linked-album")); err != nil {
		t.Fatal(err)
	}
	copy := asset
	copy.Relative = "linked-album/synthetic.flac"
	local, err := openArtworkLocal(context.Background(), copy, false, 384)
	if local != nil {
		local.close()
	}
	artworkLocalStatus(t, err, 409)
}

func TestArtworkLocalFreshKeySameMetadataReplacementLinux(t *testing.T) {
	asset, folder := artworkLocalFixture(t, false, []byte("WXYZ"))
	cover := filepath.Join(folder, "front.png")
	payload := artworkLocalPNG(t, 71)
	artworkLocalWrite(t, cover, payload)
	for _, path := range []string{cover, filepath.Join(asset.Root, asset.Relative)} {
		old := artworkLocalOpen(t, asset, false, 384)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		replacement := filepath.Join(folder, "replacement.part")
		artworkLocalWrite(t, replacement, data)
		if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacement, path); err != nil {
			t.Fatal(err)
		}
		current, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
			t.Fatal("replacement test did not preserve size/mtime")
		}
		fresh := artworkLocalOpen(t, asset, false, 384)
		if fresh.key == old.key {
			t.Fatal("fresh key missed same-size/same-mtime inode replacement")
		}
		artworkLocalExpect(t, fresh, payload)
		old.close()
		fresh.close()
	}
}

func TestArtworkLocalCancellationAndDescriptorCloseLinux(t *testing.T) {
	asset, folder := artworkLocalFixture(t, false, []byte("WXYZ"))
	artworkLocalWrite(t, filepath.Join(folder, "front.png"), artworkLocalPNG(t, 81))
	count := func() int {
		entries, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, entry := range entries {
			target, err := os.Readlink(filepath.Join("/proc/self/fd", entry.Name()))
			if err == nil && (target == asset.Root || strings.HasPrefix(target, asset.Root+string(os.PathSeparator))) {
				n++
			}
		}
		return n
	}
	before := count()
	local := artworkLocalOpen(t, asset, false, 0)
	if count() <= before {
		t.Fatal("local source did not retain its checked descriptors")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := local.load(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("load cancellation lost: %v", err)
	}
	local.close()
	if count() != before {
		t.Fatal("local source close leaked checked audio/folder descriptors")
	}
	got, err := openArtworkLocal(ctx, asset, false, 0)
	if got != nil {
		got.close()
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("open cancellation lost: %v", err)
	}
	if count() != before {
		t.Fatal("cancelled source opening leaked descriptors")
	}
}

func TestDiscArtworkUsesAlbumFolderOriginalWithoutUsingLibraryRoot(t *testing.T) {
	asset, parent := artworkLocalFixture(t, true, []byte("WXYZ"))
	disc := filepath.Join(parent, "Disc 02")
	if err := os.Mkdir(disc, 0700); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Base(asset.Relative)
	if err := os.Rename(filepath.Join(parent, filename), filepath.Join(disc, filename)); err != nil {
		t.Fatal(err)
	}
	asset.Relative = "album/Disc 02/" + filename
	artworkLocalWrite(t, filepath.Join(asset.Root, "cover.png"), artworkLocalPNG(t, 25))
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 0), nil)

	var original bytes.Buffer
	if err := png.Encode(&original, image.NewGray(image.Rect(0, 0, 3000, 3000))); err != nil {
		t.Fatal(err)
	}
	artworkLocalWrite(t, filepath.Join(parent, "cover.png"), original.Bytes())
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 0), original.Bytes())
	thumb, _, err := artworkResize(context.Background(), original.Bytes(), 384)
	if err != nil {
		t.Fatal(err)
	}
	conf, err := webp.DecodeConfig(bytes.NewReader(thumb))
	if err != nil || conf.Width != 384 || conf.Height != 384 {
		t.Fatalf("wrong thumbnail size %dx%d: %v", conf.Width, conf.Height, err)
	}
	discCover := artworkLocalPNG(t, 75)
	artworkLocalWrite(t, filepath.Join(disc, "front.png"), discCover)
	artworkLocalExpect(t, artworkLocalOpen(t, asset, false, 0), discCover)
}
