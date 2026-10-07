//go:build windows

package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsMetadataReparseBoundary(t *testing.T) {
	asset, folder, _ := metadataIntegrationAsset(t)
	outside := windowsTestDirectory(t)
	metadataIntegrationWrite(t, filepath.Join(outside, "song.lrc"), []byte("outside lyrics"))
	metadataIntegrationWrite(t, filepath.Join(outside, "front.png"), artworkLocalPNG(t, 91))
	transcodeWriteWAV(t, filepath.Join(outside, "song.wav"))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, name := range []string{"song.lrc", "front.png", "escape"} {
		link := filepath.Join(folder, name)
		if output, err := exec.CommandContext(ctx, "cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
			t.Fatalf("junction setup: %s %v", output, err)
		}
		t.Cleanup(func() { _ = os.Remove(link) })
	}
	cover := artworkLocalPNG(t, 37)
	metadataIntegrationWrite(t, filepath.Join(folder, "cover.png"), cover)
	metadataIntegrationWrite(t, filepath.Join(folder, "song.txt"), []byte("owned fallback"))
	lyrics, err := lyricsLocal(ctx, asset, true)
	if err != nil || lyrics["text"] != "owned fallback" {
		t.Fatal("sidecar reparse point escaped the album", lyrics, err)
	}
	local, err := openArtworkLocal(ctx, asset, true, 160)
	if err != nil {
		t.Fatal(err)
	}
	art, err := local.load(ctx)
	local.close()
	if err != nil || !bytes.Equal(art.data, cover) {
		t.Fatal("folder reparse point escaped the album", err)
	}
	files, err := openPropertyFiles(ctx, asset)
	if err != nil {
		t.Fatal(err)
	}
	if choices := files.candidates(); len(choices) != 1 || choices[0].Filename != "cover.png" {
		files.close()
		t.Fatal("reparse point entered artwork candidates", choices)
	}
	files.close()
	escaped := asset
	escaped.Relative = "한글 日本 🎵/Album/escape/song.wav"
	if source, err := openMetadataSource(ctx, escaped, false); err == nil {
		source.close()
		t.Fatal("metadata source followed a parent reparse point")
	}
	root, err := propertyWindowsRoot(ctx, asset.Root)
	if err != nil || root != asset.Root {
		t.Fatal("native Windows root changed", err)
	}
}
