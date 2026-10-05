package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
)

func scanLocalMP4TestAtom(key string, parts ...[]byte) []byte {
	body := bytes.Join(parts, nil)
	h := make([]byte, 8)
	binary.BigEndian.PutUint32(h, uint32(len(body)+8))
	copy(h[4:], key)
	return append(h, body...)
}

func scanLocalMP4TestData(kind uint32, value []byte) []byte {
	h := make([]byte, 8)
	binary.BigEndian.PutUint32(h, kind)
	return scanLocalMP4TestAtom("data", h, value)
}

func scanLocalMP4TestFreeform(mean, name string, values ...[]byte) []byte {
	parts := [][]byte{scanLocalMP4TestAtom("mean", make([]byte, 4), []byte(mean)), scanLocalMP4TestAtom("name", make([]byte, 4), []byte(name))}
	parts = append(parts, values...)
	return scanLocalMP4TestAtom("----", parts...)
}

func scanLocalMP4TestFile(atoms ...[]byte) []byte {
	return scanLocalMP4TestAtom("moov", scanLocalMP4TestAtom("udta", scanLocalMP4TestAtom("meta", make([]byte, 4), scanLocalMP4TestAtom("ilst", atoms...))))
}

func scanLocalMP4TestRead(data []byte) (*scanLocalRawTags, *lyricsEmbeddedReader, error) {
	r := &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(data), size: int64(len(data))}
	tags := &scanLocalRawTags{}
	err := scanLocalRawMP4(r, 0, r.size, 0, "", tags)
	return tags, r, err
}

func TestScanLocalRawMP4MutagenValues(t *testing.T) {
	// Python text_values accepts all strict UTF-8 bytes, even values labelled as
	// binary, preserves embedded NUL/control characters, and rstrips NUL only
	// from bytes. Invalid bytes are excluded individually from freeform lists.
	data := scanLocalMP4TestFile(
		scanLocalMP4TestFreeform("com.apple.iTunes", "ARTISTS",
			scanLocalMP4TestData(1, []byte("First 아티스트\x00\x00")),
			scanLocalMP4TestData(0xff000000, []byte{0, 1, 2, 0}),
			scanLocalMP4TestData(0, []byte{0xff, 0xfe}),
			scanLocalMP4TestData(21, []byte("Second 🎻"))),
		scanLocalMP4TestFreeform("com.apple.iTunes", "ARTISTS", scanLocalMP4TestData(1, []byte("Third"))),
		scanLocalMP4TestFreeform("\xe9", "\xa9", scanLocalMP4TestData(1, []byte{})),
		scanLocalMP4TestAtom("\xa9nam", scanLocalMP4TestData(0xff000000, []byte(" regular\x00 "))),
		scanLocalMP4TestAtom("\xa9ART", scanLocalMP4TestData(1, []byte("First")), scanLocalMP4TestData(0, []byte("Second"))),
		scanLocalMP4TestAtom("tmpo", scanLocalMP4TestData(21, []byte{0, 123})),
		scanLocalMP4TestAtom("cnID", scanLocalMP4TestData(0, []byte{0xff}), scanLocalMP4TestData(21, []byte{0xff, 0xff, 0xfe}), scanLocalMP4TestData(21, bytes.Repeat([]byte{0xff}, 8))),
		scanLocalMP4TestAtom("cpil", scanLocalMP4TestData(21, []byte{1}), scanLocalMP4TestData(0, []byte{0})),
		scanLocalMP4TestAtom("cpil", scanLocalMP4TestData(0, []byte{2})),
		scanLocalMP4TestAtom("pcst", scanLocalMP4TestData(21, []byte{1}), scanLocalMP4TestData(21, []byte{0, 1}), scanLocalMP4TestData(21, []byte{0})),
		scanLocalMP4TestAtom("abcd", scanLocalMP4TestData(1, []byte("unknown text"))),
		scanLocalMP4TestAtom("gnre", scanLocalMP4TestData(0, []byte{0, 18}), scanLocalMP4TestData(0, []byte{0, 0})),
		scanLocalMP4TestAtom("trkn", scanLocalMP4TestData(0, []byte{0, 0, 0, 3, 0, 12, 0, 0})),
		scanLocalMP4TestAtom("disk", scanLocalMP4TestData(0, []byte{0, 0, 0, 2, 0, 3})),
		scanLocalMP4TestAtom("covr", scanLocalMP4TestData(13, []byte("unread cover"))),
	)
	tags, _, err := scanLocalMP4TestRead(data)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"----:com.apple.iTunes:ARTISTS": {"First 아티스트", "\x00\x01\x02", "Second 🎻", "Third"},
		"----:é:©":                      {""}, "©nam": {" regular\x00 "}, "©ART": {"First", "Second"},
		"tmpo": {"123"}, "cnID": {"-1", "-2", "-1"}, "cpil": {"True"}, "pcst": {"True"}, "abcd": {"unknown text"},
		"©gen": {"Rock", "Psybient"},
	}
	if !reflect.DeepEqual(tags.values, want) || !tags.hasArt {
		t.Fatalf("raw differs: %#v art=%v", tags.values, tags.hasArt)
	}
}

func TestScanLocalRawMP4SemanticFailuresAndUnicodeLimit(t *testing.T) {
	data := scanLocalMP4TestFile(
		scanLocalMP4TestAtom("\xa9nam", scanLocalMP4TestData(1, []byte("valid but same leaf fails")), scanLocalMP4TestData(1, []byte{0xff})),
		scanLocalMP4TestAtom("abcd", scanLocalMP4TestData(0, []byte("unknown implicit binary"))),
		scanLocalMP4TestAtom("tmpo", scanLocalMP4TestData(21, []byte{123}), scanLocalMP4TestData(0x01000015, []byte{124})),
		scanLocalMP4TestAtom("\xa9alb", scanLocalMP4TestData(2, []byte("wrong type"))),
		scanLocalMP4TestFreeform("com.apple.iTunes", "BINARY", scanLocalMP4TestData(1, []byte{0xc0, 0x80})),
		scanLocalMP4TestAtom("\xa9lyr", scanLocalMP4TestData(1, []byte(strings.Repeat("🎵", 8193)+"끝"))),
	)
	tags, _, err := scanLocalMP4TestRead(data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tags.values, map[string][]string{"©lyr": {strings.Repeat("🎵", 8192)}}) {
		t.Fatalf("semantic omission or Unicode slicing differs: %#v", tags.values)
	}
}

func TestScanLocalRawMP4MalformedAndBudget(t *testing.T) {
	for name, data := range map[string][]byte{
		"truncated extended":       {0, 0, 0, 1, 'm', 'o', 'o', 'v'},
		"overflowing extended":     {0, 0, 0, 1, 'm', 'o', 'o', 'v', 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		"extent outside file":      {0, 0, 0, 255, 'm', 'o', 'o', 'v'},
		"undersized atom":          {0, 0, 0, 7, 'm', 'o', 'o', 'v'},
		"truncated meta":           scanLocalMP4TestAtom("moov", scanLocalMP4TestAtom("udta", scanLocalMP4TestAtom("meta", []byte{0}))),
		"nested zero":              scanLocalMP4TestAtom("moov", []byte{0, 0, 0, 0, 'u', 'd', 't', 'a'}),
		"trailing container bytes": scanLocalMP4TestAtom("moov", []byte{0}),
		"bad data extent":          scanLocalMP4TestFile(scanLocalMP4TestAtom("\xa9nam", []byte{0, 0, 0, 99, 'd', 'a', 't', 'a', 0, 0, 0, 1, 0, 0, 0, 0})),
		"truncated freeform":       scanLocalMP4TestFile(scanLocalMP4TestAtom("----", []byte{0, 0, 0, 12})),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := scanLocalMP4TestRead(data); !errors.Is(err, errLyricsEmbeddedMalformed) {
				t.Fatalf("structural failure lost: %v", err)
			}
		})
	}
	data := scanLocalMP4TestFile(scanLocalMP4TestAtom("\xa9nam", scanLocalMP4TestData(1, bytes.Repeat([]byte{'x'}, lyricsEmbeddedValueLimit))))
	if _, _, err := scanLocalMP4TestRead(data); !errors.Is(err, errLyricsEmbeddedBudget) {
		t.Fatalf("value budget lost: %v", err)
	}
	r := &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(nil)}
	if err := scanLocalRawMP4(r, 0, 0, 9, "", &scanLocalRawTags{}); !errors.Is(err, errLyricsEmbeddedBudget) {
		t.Fatalf("depth budget lost: %v", err)
	}
	data = bytes.Repeat(scanLocalMP4TestAtom("free"), 65537)
	if _, _, err := scanLocalMP4TestRead(data); !errors.Is(err, errLyricsEmbeddedBudget) {
		t.Fatalf("operation budget lost: %v", err)
	}
}

func TestScanLocalRawMP4LargeMediaSkippedAndOwnership(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "synthetic-mp4-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	const mediaSize = 32 << 20
	h := make([]byte, 16)
	binary.BigEndian.PutUint32(h, 1)
	copy(h[4:], "mdat")
	binary.BigEndian.PutUint64(h[8:], mediaSize)
	if _, err = f.WriteAt(h, 0); err != nil {
		t.Fatal(err)
	}
	cover := make([]byte, 8)
	binary.BigEndian.PutUint32(cover, mediaSize)
	copy(cover[4:], "covr")
	meta := scanLocalMP4TestFile(scanLocalMP4TestAtom("\xa9nam", scanLocalMP4TestData(1, []byte("after media"))))
	// Expand the enclosing container sizes and append a sparse cover atom.
	for _, offset := range []int{0, 8, 16, 28} {
		binary.BigEndian.PutUint32(meta[offset:], binary.BigEndian.Uint32(meta[offset:])+mediaSize)
	}
	meta = append(meta, cover...)
	if _, err = f.WriteAt(meta, mediaSize); err != nil {
		t.Fatal(err)
	}
	size := int64(mediaSize + len(meta) - 8 + mediaSize)
	if err = f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Seek(7, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	r := &lyricsEmbeddedReader{ctx: context.Background(), r: f, size: size, byteLimit: 1024}
	tags := &scanLocalRawTags{}
	if err = scanLocalRawMP4(r, 0, size, 0, "", tags); err != nil || !tags.hasArt || tags.values["©nam"][0] != "after media" {
		t.Fatalf("media payload was read: %v %#v art=%v", err, tags.values, tags.hasArt)
	}
	if at, err := f.Seek(0, io.SeekCurrent); err != nil || at != 7 {
		t.Fatalf("caller seek position changed: %d %v", at, err)
	}
	if _, err := f.Stat(); err != nil {
		t.Fatal("caller descriptor closed")
	}
}

type scanLocalMP4CancelReader struct {
	io.ReaderAt
	cancel context.CancelFunc
}

func (r scanLocalMP4CancelReader) ReadAt(b []byte, offset int64) (int, error) {
	n, err := r.ReaderAt.ReadAt(b, offset)
	r.cancel()
	return n, err
}

func TestScanLocalRawMP4CancellationAndCanonicalPath(t *testing.T) {
	data := scanLocalMP4TestFile(scanLocalMP4TestAtom("\xa9nam", scanLocalMP4TestData(1, []byte("first"))))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &lyricsEmbeddedReader{ctx: ctx, r: scanLocalMP4CancelReader{bytes.NewReader(data), cancel}, size: int64(len(data))}
	if err := scanLocalRawMP4(r, 0, r.size, 0, "", &scanLocalRawTags{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	data = append(data, scanLocalMP4TestFile(scanLocalMP4TestAtom("\xa9nam", scanLocalMP4TestData(1, []byte("second"))))...)
	tags, _, err := scanLocalMP4TestRead(data)
	if err != nil || !reflect.DeepEqual(tags.values["©nam"], []string{"first"}) {
		t.Fatalf("first canonical path differs: %#v %v", tags.values, err)
	}
	data = scanLocalMP4TestAtom("moov", scanLocalMP4TestAtom("meta", make([]byte, 4), scanLocalMP4TestAtom("ilst", scanLocalMP4TestAtom("\xa9nam", scanLocalMP4TestData(1, []byte("direct"))))))
	tags, _, err = scanLocalMP4TestRead(data)
	if err != nil || len(tags.values) != 0 {
		t.Fatalf("Mutagen ignores direct moov/meta: %#v %v", tags.values, err)
	}
}

type scanLocalMP4FailReader struct{ err error }

func (r scanLocalMP4FailReader) ReadAt([]byte, int64) (int, error) { return 0, r.err }

func TestScanLocalRawMP4IOFailureAndUnusualArtworkKey(t *testing.T) {
	failure := errors.New("synthetic descriptor failure")
	r := &lyricsEmbeddedReader{ctx: context.Background(), r: scanLocalMP4FailReader{failure}, size: 8}
	if err := scanLocalRawMP4(r, 0, 8, 0, "", &scanLocalRawTags{}); !errors.Is(err, failure) {
		t.Fatalf("descriptor failure lost: %v", err)
	}
	data := scanLocalMP4TestFile(scanLocalMP4TestAtom("APIC", scanLocalMP4TestData(1, []byte("valid unknown textual atom"))))
	tags, _, err := scanLocalMP4TestRead(data)
	if err != nil || !tags.hasArt || len(tags.values) != 0 {
		t.Fatalf("scanner APIC omission differs: %#v art=%v %v", tags.values, tags.hasArt, err)
	}
}
