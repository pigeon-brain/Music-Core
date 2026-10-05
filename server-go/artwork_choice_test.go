//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"syscall"
	"testing"
	"time"

	"golang.org/x/text/cases"
)

func artworkChoiceOpen(t *testing.T, asset mediaAsset, filename string) *artworkChoice {
	t.Helper()
	choice, err := openArtworkChoice(context.Background(), asset, filename)
	if err != nil {
		t.Fatalf("open %q: %v", filename, err)
	}
	t.Cleanup(choice.close)
	return choice
}

func artworkChoiceExpectMissing(t *testing.T, asset mediaAsset, name string) {
	t.Helper()
	choice, err := openArtworkChoice(context.Background(), asset, name)
	if choice != nil {
		choice.close()
		t.Fatalf("unexpected choice for %q", name)
	}
	var failure *coreHTTPError
	if !errors.As(err, &failure) || failure.Status != 404 || failure.Message != "같은 앨범 폴더에서 사진을 찾을 수 없습니다." {
		t.Fatalf("missing %q: %v", name, err)
	}
}

func TestArtworkChoiceCasefoldBoundAndExactName(t *testing.T) {
	asset, parent := artworkLocalFixture(t, true, []byte("synthetic audio"))
	image := artworkLocalPNG(t, 31)
	// Creating higher names first ensures the limit is applied after sorting.
	for _, name := range []string{"STRASZ.png", "Straße.PNG", ".png", "poster.gif"} {
		artworkLocalWrite(t, filepath.Join(parent, name), image)
	}
	for i := 126; i >= 0; i-- {
		artworkLocalWrite(t, filepath.Join(parent, fmt.Sprintf("a%03d.png", i)), image)
	}
	choice := artworkChoiceOpen(t, asset, "Straße.PNG")
	if !bytes.Equal(choice.art.data, image) || choice.art.mime != "image/png" || choice.key == "" {
		t.Fatal("wrong selected artwork")
	}
	candidates, err := artworkChoiceCandidates(context.Background(), choice.source.parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 128 || cap(candidates) != 128 || candidates[127].name != "Straße.PNG" {
		t.Fatalf("wrong bounded casefold result: length=%d capacity=%d last=%q", len(candidates), cap(candidates), candidates[len(candidates)-1].name)
	}
	for _, name := range []string{"STRASZ.png", "straße.PNG", ".png", "poster.gif"} {
		artworkChoiceExpectMissing(t, asset, name)
	}
}

func TestArtworkChoiceUnicodeStableSort(t *testing.T) {
	asset, parent := artworkLocalFixture(t, false, []byte("synthetic audio"))
	for _, name := range []string{"ẞ.png", "ss.png", "Σ.png", "σ.png", "ς.png", "K.png", "k.png", "Ａ.png", "z.png", ".cover.PNG"} {
		artworkLocalWrite(t, filepath.Join(parent, name), artworkLocalPNG(t, 11))
	}
	source, err := openMetadataSource(context.Background(), asset, false)
	if err != nil {
		t.Fatal(err)
	}
	defer source.close()
	// os.ReadDir sorts its result; File.ReadDir preserves the iterator order
	// that Python uses to break equal casefold keys.
	directory, err := openOriginalBeneath(source.parent, []string{"."})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := directory.ReadDir(-1)
	directory.Close()
	if err != nil {
		t.Fatal(err)
	}
	var expected []string
	for _, entry := range entries {
		if artworkChoiceExtension(entry.Name()) {
			expected = append(expected, entry.Name())
		}
	}
	fold := cases.Fold()
	sort.SliceStable(expected, func(i, j int) bool { return fold.String(expected[i]) < fold.String(expected[j]) })
	actual, err := artworkChoiceCandidates(context.Background(), source.parent)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, candidate := range actual {
		names = append(names, candidate.name)
	}
	if !reflect.DeepEqual(names, expected) || names[len(names)-1] != "Ａ.png" {
		t.Fatalf("Unicode sort differs: got %q, want %q", names, expected)
	}
}

func TestArtworkChoiceRejectsTraversalSymlinkFIFOAndOversize(t *testing.T) {
	asset, parent := artworkLocalFixture(t, true, []byte("synthetic audio"))
	image := artworkLocalPNG(t, 43)
	artworkLocalWrite(t, filepath.Join(parent, "valid.png"), image)
	outside := filepath.Join(asset.Root, "outside.png")
	artworkLocalWrite(t, outside, image)
	if err := os.Symlink(outside, filepath.Join(parent, "link.png")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(parent, "pipe.png"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(parent, "directory.png"), 0700); err != nil {
		t.Fatal(err)
	}
	large, err := os.Create(filepath.Join(parent, "large.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := large.Truncate(artworkOriginalMaxBytes + 1); err != nil {
		large.Close()
		t.Fatal(err)
	}
	large.Close()
	for _, name := range []string{"", ".", "..", "../outside.png", outside, "valid.png/anything.png", "valid.png\x00", "link.png", "pipe.png", "directory.png", "large.png"} {
		artworkChoiceExpectMissing(t, asset, name)
	}
	choice := artworkChoiceOpen(t, asset, "valid.png")
	if !bytes.Equal(choice.art.data, image) {
		t.Fatal("valid sibling rejected")
	}
	// The limit is inclusive, and candidate selection does not require valid
	// compressed pixels. The caller's renderer performs image validation.
	boundary := filepath.Join(parent, "boundary.png")
	file, err := os.Create(boundary)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(artworkOriginalMaxBytes); err != nil {
		file.Close()
		t.Fatal(err)
	}
	file.Close()
	bounded := artworkChoiceOpen(t, asset, "boundary.png")
	if len(bounded.art.data) != artworkOriginalMaxBytes || bounded.art.mime != "" {
		t.Fatal("32 MiB boundary or invalid MIME differs")
	}
}

func TestArtworkChoiceKeyTracksReplacementAndSource(t *testing.T) {
	asset, parent := artworkLocalFixture(t, true, []byte("synthetic audio"))
	path := filepath.Join(parent, "selected.png")
	image := artworkLocalPNG(t, 17)
	initial := artworkLocalWrite(t, path, image)
	first := artworkChoiceOpen(t, asset, "selected.png")
	stable := artworkChoiceOpen(t, asset, "selected.png")
	if first.key != stable.key {
		t.Fatal("unchanged source produced different keys")
	}
	if err := first.revalidate(context.Background(), asset); err != nil {
		t.Fatalf("unchanged revalidation failed: %v", err)
	}
	replacement := filepath.Join(parent, "replacement")
	artworkLocalWrite(t, replacement, image)
	if err := os.Chtimes(replacement, initial.ModTime(), initial.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	second := artworkChoiceOpen(t, asset, "selected.png")
	if first.key == second.key {
		t.Fatal("same-size, same-mtime image replacement was not detected")
	}
	var changedFailure *coreHTTPError
	if err := first.revalidate(context.Background(), asset); !errors.As(err, &changedFailure) || changedFailure.Status != 409 {
		t.Fatalf("replaced candidate was not rejected: %v", err)
	}
	audio := filepath.Join(asset.Root, filepath.FromSlash(asset.Relative))
	info, err := os.Stat(audio)
	if err != nil {
		t.Fatal(err)
	}
	artworkLocalWrite(t, replacement, []byte("synthetic audio"))
	if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, audio); err != nil {
		t.Fatal(err)
	}
	third := artworkChoiceOpen(t, asset, "selected.png")
	if second.key == third.key {
		t.Fatal("audio replacement was not detected")
	}
	if err := second.revalidate(context.Background(), asset); !errors.As(err, &changedFailure) || changedFailure.Status != 409 {
		t.Fatalf("replaced audio was not rejected: %v", err)
	}
	changed := asset
	changed.Revision = "new-database-revision"
	if fourth := artworkChoiceOpen(t, changed, "selected.png"); third.key == fourth.key {
		t.Fatal("database source revision was not detected")
	}
	first.close()
	if first.source != nil || first.file != nil || len(first.art.data) != 0 {
		t.Fatal("closed choice retained source descriptors or original bytes")
	}
}

func TestArtworkChoiceRevalidationChecksMembershipAndMount(t *testing.T) {
	asset, parent := artworkLocalFixture(t, true, []byte("synthetic audio"))
	image := artworkLocalPNG(t, 17)
	artworkLocalWrite(t, filepath.Join(parent, "selected.png"), image)
	first := artworkChoiceOpen(t, asset, "selected.png")
	artworkLocalWrite(t, filepath.Join(parent, "added.png"), image)
	var failure *coreHTTPError
	if err := first.revalidate(context.Background(), asset); !errors.As(err, &failure) || failure.Status != 409 {
		t.Fatalf("changed membership was not rejected: %v", err)
	}
	current := artworkChoiceOpen(t, asset, "selected.png")
	if err := os.Rename(parent, parent+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	artworkLocalWrite(t, filepath.Join(parent, "synthetic.flac"), []byte("synthetic audio"))
	artworkLocalWrite(t, filepath.Join(parent, "selected.png"), image)
	if err := current.revalidate(context.Background(), asset); !errors.As(err, &failure) || failure.Status != 409 {
		t.Fatalf("replaced parent directory was not rejected: %v", err)
	}
	updated := artworkChoiceOpen(t, asset, "selected.png")
	wrongMount := asset
	wrongMount.Identity = "different-mount"
	if err := updated.revalidate(context.Background(), wrongMount); err == nil {
		t.Fatal("different mount identity was accepted")
	}
	if err := os.Remove(filepath.Join(parent, "selected.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(parent+"-old", "selected.png"), filepath.Join(parent, "selected.png")); err != nil {
		t.Fatal(err)
	}
	if err := updated.revalidate(context.Background(), asset); !errors.As(err, &failure) || failure.Status != 409 {
		t.Fatalf("symlink replacement was not rejected: %v", err)
	}
}

type artworkChoiceCancelContext struct {
	context.Context
	calls, cancelAt int
}

func (ctx *artworkChoiceCancelContext) Err() error {
	ctx.calls++
	if ctx.calls >= ctx.cancelAt {
		return context.Canceled
	}
	return nil
}

func TestArtworkChoiceContextCancellation(t *testing.T) {
	asset, parent := artworkLocalFixture(t, false, []byte("synthetic audio"))
	image := artworkLocalPNG(t, 1)
	for i := 0; i < 64; i++ {
		artworkLocalWrite(t, filepath.Join(parent, fmt.Sprintf("cover-%03d.png", i)), image)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if choice, err := openArtworkChoice(ctx, asset, "cover-000.png"); choice != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancelled open: %v", err)
	}
	during := &artworkChoiceCancelContext{Context: context.Background(), cancelAt: 12}
	if choice, err := openArtworkChoice(during, asset, "cover-000.png"); choice != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("directory scan cancellation: %v", err)
	}
	source, err := openMetadataSource(context.Background(), asset, false)
	if err != nil {
		t.Fatal(err)
	}
	defer source.close()
	reader := artworkChoiceReader{ctx, source.audio}
	if _, err := reader.Read(make([]byte, 32)); !errors.Is(err, context.Canceled) {
		t.Fatalf("read cancellation: %v", err)
	}
	deadline, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	if choice, err := openArtworkChoice(deadline, asset, "cover-000.png"); choice != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired deadline: %v", err)
	}
}
