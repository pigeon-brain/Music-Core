//go:build linux

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func playbackBitrateLinuxAsset(t *testing.T, root, path, hash string) mediaAsset {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal("synthetic file stat failed")
	}
	return mediaAsset{ID: "synthetic-asset", Root: root, Identity: originalTestIdentity(t, root), Relative: filepath.Base(path), Size: strconv.FormatInt(info.Size(), 10), Mtime: strconv.FormatInt(info.ModTime().UnixNano(), 10), Revision: hash, Status: "available", LibraryStatus: "available"}
}
func TestPlaybackBitrateLinuxFFprobe(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Fatal("Linux bitrate integration requires installed ffprobe")
	}
	root := t.TempDir()
	cases := playbackBitrateCases(t)
	for _, item := range cases {
		t.Run(item.Name, func(t *testing.T) {
			path := playbackBitrateFixtureFile(t, root, item)
			tx := &playbackBitrateTx{asset: playbackBitrateLinuxAsset(t, root, path, item.SHA256)}
			var cache playbackBitrateCache
			defer cache.close()
			value, err := cache.bitrate(context.Background(), tx, "synthetic-asset", item.SHA256)
			if err != nil || value != item.Bitrate {
				t.Fatalf("actual descriptor probe=%v, Mutagen=%v, error=%T", value, item.Bitrate, err)
			}
			if err = os.Remove(path); err != nil {
				t.Fatal("probe retained synthetic file")
			}
			cached, err := cache.bitrate(context.Background(), tx, "synthetic-asset", item.SHA256)
			if err != nil || cached != value || tx.calls != 1 {
				t.Fatal("measurement including zero was not cached")
			}
		})
	}
}
func TestPlaybackBitrateLinuxResolveAndHandle(t *testing.T) {
	root := t.TempDir()
	item := playbackBitrateCases(t)[0]
	path := playbackBitrateFixtureFile(t, root, item)
	tx := &playbackBitrateTx{asset: playbackBitrateLinuxAsset(t, root, path, item.SHA256)}
	var cache playbackBitrateCache
	defer cache.close()
	if err := os.Rename(path, path+".moved"); err != nil {
		t.Fatal(err)
	}
	_, err := cache.bitrate(context.Background(), tx, "synthetic-asset", item.SHA256)
	var failure *coreHTTPError
	if !errors.As(err, &failure) || failure.Status != 409 || strings.Contains(err.Error(), root) || len(cache.values) != 0 {
		t.Fatal("source resolve failure was leaked or cached")
	}
	if err = os.Rename(path+".moved", path); err != nil {
		t.Fatal(err)
	}
	value, err := cache.bitrate(context.Background(), tx, "synthetic-asset", item.SHA256)
	if err != nil || value != item.Bitrate {
		t.Fatal("restored source did not recover")
	}
	file, err := openOriginal(tx.asset.Root, tx.asset.Identity, tx.asset.Relative, tx.asset.Size, tx.asset.Mtime)
	if err != nil {
		t.Fatal("verified descriptor open failed")
	}
	defer file.Close()
	if err = os.Rename(path, path+".replaced"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("invalid replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	value, err = playbackProbeBitrate(context.Background(), file)
	if err != nil || value != item.Bitrate {
		t.Fatal("probe reopened pathname instead of inherited verified descriptor")
	}
}
func TestPlaybackBitrateLinuxProbeBounds(t *testing.T) {
	root := t.TempDir()
	item := playbackBitrateCases(t)[0]
	path := playbackBitrateFixtureFile(t, root, item)
	asset := playbackBitrateLinuxAsset(t, root, path, item.SHA256)
	file, err := openOriginal(asset.Root, asset.Identity, asset.Relative, asset.Size, asset.Mtime)
	if err != nil {
		t.Fatal("verified fixture open failed")
	}
	defer file.Close()
	for _, item := range []struct{ name, script string }{
		{"timeout", "#!/bin/sh\nsleep 30 &\nwait\n"},
		{"oversize", "#!/bin/sh\nprintf '" + strings.Repeat("x", 17000) + "'\n"},
		{"invalid-json", "#!/bin/sh\nprintf 'invalid'\n"},
	} {
		t.Run(item.name, func(t *testing.T) {
			executable := filepath.Join(root, item.name)
			if err := os.WriteFile(executable, []byte(item.script), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			started := time.Now()
			_, err := playbackProbeBitrateCommand(ctx, file, executable)
			if !errors.Is(err, errPlaybackBitrateProbe) || time.Since(started) > 2*time.Second || strings.Contains(err.Error(), root) {
				t.Fatal("probe deadline/output boundary failed")
			}
		})
	}
}
