//go:build linux || windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func metadataIntegrationAsset(t *testing.T) (mediaAsset, string, string) {
	t.Helper()
	root, directory := scanIntegrationRoot(t)
	folder := filepath.Join(directory, "한글 日本 🎵", "Album")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(folder, "song.wav")
	transcodeWriteWAV(t, name)
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	size, mtime := scanLocalStat(info)
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	return mediaAsset{ID: "synthetic-metadata-asset", Library: "synthetic-metadata-library", Root: directory,
		Identity: root.identity, Relative: "한글 日本 🎵/Album/song.wav", Size: size, Mtime: mtime,
		Revision: hex.EncodeToString(digest[:]), Status: "available", LibraryStatus: "ready"}, folder, name
}

func metadataIntegrationWrite(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestMetadataLocalReadAndReplacementIntegration(t *testing.T) {
	asset, folder, audio := metadataIntegrationAsset(t)
	before, err := os.ReadFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	front, cover := artworkLocalPNG(t, 17), artworkLocalPNG(t, 31)
	metadataIntegrationWrite(t, filepath.Join(folder, "front.png"), front)
	metadataIntegrationWrite(t, filepath.Join(folder, "cover.png"), cover)
	metadataIntegrationWrite(t, filepath.Join(folder, "song.lrc"), []byte("[00:01.00]한글 日本 🎵\n"))
	ctx := context.Background()
	lyrics, err := lyricsLocal(ctx, asset, true)
	if err != nil || lyrics["source"] != "sidecar" || lyrics["synced"] != true || lyrics["text"] != "한글 日本 🎵" {
		t.Fatal("native sidecar lyrics changed", lyrics, err)
	}
	local, err := openArtworkLocal(ctx, asset, true, 160)
	if err != nil {
		t.Fatal(err)
	}
	art, err := local.load(ctx)
	local.close()
	if err != nil || art.mime != "image/png" || !bytes.Equal(art.data, front) {
		t.Fatal("folder cover priority changed", err)
	}
	files, err := openPropertyFiles(ctx, asset)
	if err != nil {
		t.Fatal(err)
	}
	defer files.close()
	candidates := files.candidates()
	if len(candidates) != 2 || candidates[0].Filename != "cover.png" || candidates[1].Filename != "front.png" {
		t.Fatal("property artwork candidates changed", candidates)
	}
	if err := files.revalidate(ctx, asset); err != nil {
		t.Fatal(err)
	}
	choice, err := openArtworkChoice(ctx, asset, "front.png")
	if err != nil {
		t.Fatal(err)
	}
	defer choice.close()
	if !bytes.Equal(choice.art.data, front) {
		t.Fatal("selected artwork bytes changed")
	}
	if err := choice.revalidate(ctx, asset); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../front.png", "front.png:stream", "front.png/child.png", "missing.png"} {
		if value, err := openArtworkChoice(ctx, asset, name); err == nil {
			value.close()
			t.Fatal("invalid artwork choice accepted")
		}
	}
	frontName := filepath.Join(folder, "front.png")
	old, err := os.Stat(frontName)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(frontName, filepath.Join(folder, "old.bin")); err != nil {
		t.Fatal(err)
	}
	metadataIntegrationWrite(t, frontName, front)
	if err := os.Chtimes(frontName, old.ModTime(), old.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := choice.revalidate(ctx, asset); err == nil {
		t.Fatal("same-size/mtime artwork replacement was accepted")
	}
	if err := files.revalidate(ctx, asset); err == nil {
		t.Fatal("properties accepted a changed candidate")
	}
	fresh, err := openArtworkChoice(ctx, asset, "front.png")
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.close()
	if fresh.key == choice.key {
		t.Fatal("new original reused the previous artwork key")
	}
	stale := asset
	stale.Size = "1"
	if _, err := lyricsLocal(ctx, stale, true); err == nil {
		t.Fatal("offline lyrics accepted a stale audio version")
	}
	if value, err := openPropertyFiles(ctx, stale); err == nil {
		value.close()
		t.Fatal("properties accepted stale audio")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := lyricsLocal(canceled, asset, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := openPropertyFiles(canceled, asset); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	after, err := os.ReadFile(audio)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("metadata readers changed original audio", err)
	}
}

func TestMetadataLocalCandidateBoundAndLyricsFallback(t *testing.T) {
	asset, folder, _ := metadataIntegrationAsset(t)
	for i := 0; i < 130; i++ {
		metadataIntegrationWrite(t, filepath.Join(folder, fmt.Sprintf("%03d.png", i)), artworkLocalPNG(t, byte(i)))
	}
	files, err := openPropertyFiles(context.Background(), asset)
	if err != nil {
		t.Fatal(err)
	}
	defer files.close()
	candidates := files.candidates()
	if len(candidates) != 128 || candidates[0].Filename != "000.png" || candidates[127].Filename != "127.png" {
		t.Fatal("bounded ordered candidates changed", len(candidates))
	}
	metadataIntegrationWrite(t, filepath.Join(folder, "song.txt"), []byte("plain fallback"))
	lyrics, err := lyricsLocal(context.Background(), asset, false)
	if err != nil || lyrics["text"] != "plain fallback" {
		t.Fatal(lyrics, err)
	}
	metadataIntegrationWrite(t, filepath.Join(folder, "song.lrc"), nil)
	lyrics, err = lyricsLocal(context.Background(), asset, false)
	if err != nil || lyrics["text"] != "" {
		t.Fatal("empty selected LRC must fall back to embedded, not TXT", lyrics, err)
	}
}
