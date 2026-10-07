//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsCacheHandles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "cache")
	directory, err := transcodeDirectory(path)
	if err != nil {
		t.Fatalf("cache directory: %v", err)
	}
	defer directory.Close()
	security, err := windows.GetSecurityInfo(windows.Handle(directory.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	acl := security.String()
	if strings.Contains(acl, ";;;WD)") || strings.Contains(acl, ";;;BU)") || strings.Contains(acl, ";;;AU)") || !strings.Contains(acl, "D:P") {
		t.Fatal("cache ACL is not private and protected")
	}
	file, err := transcodeOpen(directory, "stage.audio", os.O_CREATE|os.O_EXCL|os.O_RDWR)
	if err != nil {
		t.Fatalf("cache create: %v", err)
	}
	if _, err := io.WriteString(file, "synthetic bytes"); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := offlineRename(directory, "stage.audio", "published.audio"); err != nil {
		file.Close()
		t.Fatalf("atomic publish: %v", err)
	}
	if err := offlinePublishSync(directory, file); err != nil {
		file.Close()
		t.Fatal(err)
	}
	file.Close()
	read, err := transcodeOpen(directory, "published.audio", os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	if _, err := read.Write([]byte("x")); err == nil {
		t.Fatal("read-only cache handle allowed content write")
	}
	if err := transcodeTouch(read, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		entries, err := transcodeEntries(directory)
		if err != nil || len(entries) != 1 || entries[0].Name() != "published.audio" {
			t.Fatalf("fresh directory cursor: %v", err)
		}
	}
	if free, err := transcodeFree(directory); err != nil || free == 0 {
		t.Fatalf("handle-relative free space: %v", err)
	}
	if err := transcodeUnlink(directory, "published.audio"); err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(read); err != nil || string(data) != "synthetic bytes" {
		t.Fatal("unlink invalidated an existing read lease")
	}
	if _, err := transcodeOpen(directory, "published.audio", os.O_RDONLY); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unlinked cache remained visible: %v", err)
	}
	if err := transcodeUnlink(directory, "published.audio"); err != nil {
		t.Fatal("missing cleanup is not idempotent")
	}
	for _, name := range []string{"../outside", "x:stream", "NUL", "CON.txt", "trailing.", "a\\b"} {
		if f, err := transcodeOpen(directory, name, os.O_CREATE|os.O_EXCL|os.O_RDWR); err == nil {
			f.Close()
			t.Fatalf("unsafe cache name accepted: %q", name)
		}
	}
}

func TestWindowsCacheRejectsLinks(t *testing.T) {
	base := t.TempDir()
	directory, err := transcodeDirectory(filepath.Join(base, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	outside := filepath.Join(base, "outside.audio")
	if err := os.WriteFile(outside, []byte("must survive"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(directory.Name(), "hard.audio")); err != nil {
		t.Fatal(err)
	}
	if f, err := transcodeOpen(directory, "hard.audio", os.O_RDWR|os.O_TRUNC); err == nil {
		f.Close()
		t.Fatal("cache truncated a hard-linked original")
	}
	if err := transcodeUnlink(directory, "hard.audio"); err == nil {
		t.Fatal("cache removed a hard-linked entry")
	}
	junction := filepath.Join(directory.Name(), "junction")
	if err := exec.Command("cmd", "/c", "mklink", "/J", junction, base).Run(); err != nil {
		t.Fatal("junction fixture creation failed")
	}
	if f, err := transcodeDirectory(junction); err == nil {
		f.Close()
		t.Fatal("cache followed a directory junction")
	}
	if f, err := transcodeOpen(directory, "junction", os.O_RDONLY); err == nil {
		f.Close()
		t.Fatal("cache accepted a reparse point")
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "must survive" {
		t.Fatal("hostile cache changed the original")
	}
}

type windowsOfflineTransport func(*http.Request) (*http.Response, error)

func (f windowsOfflineTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWindowsOfflineCachePublishRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache")
	cache, err := newOfflineCache(path, 16<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.close()
	body := "synthetic original bytes"
	media := &remoteMedia{base: "http://synthetic.example.test", client: &http.Client{Transport: windowsOfflineTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"audio/flac"}, "Content-Length": {strconv.Itoa(len(body))}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
	stage, err := cache.download(context.Background(), media)
	if err != nil {
		t.Fatalf("offline download: %v", err)
	}
	if err := cache.publish(stage); err != nil {
		cache.discard(stage)
		t.Fatalf("offline publish: %v", err)
	}
	digest, size := stage.digest, stage.size
	cache.discard(stage)
	if err := cache.close(); err != nil {
		t.Fatal(err)
	}
	cache, err = newOfflineCache(path, 16<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.close()
	file, release, err := cache.open(digest, size)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(file)
	file.Close()
	release()
	if err != nil || string(data) != body {
		t.Fatal("published original changed across restart")
	}
}

func TestWindowsFFmpegPinnedSource(t *testing.T) {
	binary, probe := transcodeRemoteTools(t)
	path := filepath.Join(t.TempDir(), "original.wav")
	transcodeWriteWAV(t, path)
	directory, err := standaloneOpenDirectory(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	source, err := windowsOpenRelative(directory, filepath.Base(path), false)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if _, err := source.Seek(17, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	checked, err := transcodeSource(source)
	if err != nil {
		t.Fatal(err)
	}
	defer checked.Close()
	if !windowsMetadataReadOnly(checked) {
		t.Fatal("encoder source retained write rights")
	}
	if err := os.Rename(path, path+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("invalid replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	args, err := transcodeCommand(binary, transcodeInputSource, map[string]any{"codec": "flac", "sample_rate": 22050, "bit_depth": 16}, 0.125)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, args[0], args[1:]...)
	transcodeProcess(command, checked)
	data, err := command.Output()
	if err != nil || len(data) < 100 || string(data[:4]) != "fLaC" {
		t.Fatalf("seekable pinned FFmpeg input failed: %v", err)
	}
	if offset, err := source.Seek(0, io.SeekCurrent); err != nil || offset != 17 {
		t.Fatal("encoder changed its parent's original offset")
	}
	for _, item := range playbackBitrateCases(t) {
		if !item.FFprobeValid {
			continue
		}
		filePath := playbackBitrateFixtureFile(t, t.TempDir(), item)
		file, err := os.Open(filePath)
		if err != nil {
			t.Fatal(err)
		}
		value, err := playbackProbeBitrateCommand(context.Background(), file, probe)
		file.Close()
		if err != nil || value != item.Bitrate {
			t.Fatalf("native %s bitrate differs: value=%v error=%v", item.Name, value, err)
		}
	}
}

func TestWindowsArtworkDiskReplaceAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "covers")
	webp := artworkCacheTestWebP(t)
	render := func(_ context.Context, data []byte, _ int) ([]byte, string, error) { return data, "image/webp", nil }
	runtime := newArtworkRuntime(path, 16<<20, render)
	defer runtime.close()
	if runtime.directory == nil {
		t.Fatal("cover cache startup failed")
	}
	runtime.diskWrite("synthetic-cover", artworkBytes{data: webp, mime: "image/webp"})
	held, err := transcodeOpen(runtime.directory, artworkCacheName("synthetic-cover"), os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	updated := append(append([]byte{}, webp...), []byte("synthetic trailing bytes")...)
	runtime.diskWrite("synthetic-cover", artworkBytes{data: updated, mime: "image/webp"})
	data, err := io.ReadAll(held)
	if err != nil || !bytes.Equal(data, webp) {
		t.Fatal("cover replacement changed a held read lease")
	}
	value, ok := runtime.diskRead("synthetic-cover")
	if !ok || !bytes.Equal(value.data, updated) {
		t.Fatal("atomic cover replacement did not become visible")
	}
	runtime.close()
	restarted := newArtworkRuntime(path, 16<<20, render)
	defer restarted.close()
	value, ok = restarted.diskRead("synthetic-cover")
	if !ok || !bytes.Equal(value.data, updated) {
		t.Fatal("cover cache did not survive restart")
	}
}
