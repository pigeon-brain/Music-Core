package main

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func scanID3TestSafe(n int) []byte {
	return []byte{byte(n >> 21 & 127), byte(n >> 14 & 127), byte(n >> 7 & 127), byte(n & 127)}
}

func scanID3TestFrame(version byte, key string, flags uint16, payload []byte) []byte {
	b := []byte(key)
	if version == 2 {
		b = append(b, byte(len(payload)>>16), byte(len(payload)>>8), byte(len(payload)))
	} else {
		n := make([]byte, 4)
		binary.BigEndian.PutUint32(n, uint32(len(payload)))
		if version == 4 {
			n = scanID3TestSafe(len(payload))
		}
		b = append(b, n...)
		b = append(b, byte(flags>>8), byte(flags))
	}
	return append(b, payload...)
}

func scanID3TestTag(version, flags byte, frames ...[]byte) []byte {
	var payload []byte
	for _, f := range frames {
		payload = append(payload, f...)
	}
	b := []byte{'I', 'D', '3', version, 0, flags}
	b = append(b, scanID3TestSafe(len(payload))...)
	return append(b, payload...)
}

func scanID3TestRead(b []byte) (*scanLocalRawTags, *lyricsEmbeddedReader, error) {
	r := &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(b), size: int64(len(b))}
	tags := &scanLocalRawTags{}
	next, err := scanLocalRawID3(r, 0, r.size, tags)
	if err == nil && next != r.size {
		return tags, r, errors.New("unexpected tag end")
	}
	return tags, r, err
}

func TestScanLocalRawID3TextArrays(t *testing.T) {
	// Expected arrays are from Mutagen 1.48.1 TextFrame/MultiSpec load behavior.
	b := scanID3TestTag(4, 0,
		scanID3TestFrame(4, "TPE1", 0, []byte("\x03첫 가수\x00Second 🎻\x00Second 🎻\x00")),
		scanID3TestFrame(4, "TXXX", 0, []byte("\x03MusicBrainz Track Id\x00first\x00second\x00")),
		scanID3TestFrame(4, "COMM", 0, []byte("\x03engnotes\x00one\x00two")),
		scanID3TestFrame(4, "USLT", 0, []byte("\x03kor가사\x00첫 줄\n둘째 줄")),
		scanID3TestFrame(4, "USER", 0, []byte("\x03engterms")),
		scanID3TestFrame(4, "WOAR", 0, []byte("https://example.test")),
	)
	tags, _, err := scanID3TestRead(b)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"TPE1": {"첫 가수", "Second 🎻", "Second 🎻"}, "TXXX:MusicBrainz Track Id": {"first", "second"}, "COMM:notes:eng": {"one", "two"}, "USLT:가사:kor": {"첫 줄\n둘째 줄"}, "USER:eng": {"terms"}}
	if !reflect.DeepEqual(tags.values, want) {
		t.Fatalf("raw = %#v; want %#v", tags.values, want)
	}
}

func TestScanLocalRawID3UTF16AndDuplicateMerge(t *testing.T) {
	// UTF-16 values have separate BOMs. Legacy writers also omit later BOMs.
	first := []byte{1, 255, 254, 0, 172, 0, 0, 254, 255, 0, 66, 0, 0}
	b := scanID3TestTag(3, 0,
		scanID3TestFrame(3, "TPE1", 0, first),
		scanID3TestFrame(3, "TPE1", 0, []byte("\x03B\x00C\x00\x00\x00")),
		scanID3TestFrame(3, "TIT2", 0, []byte{1, 'A', 0, 'B', 0}),
		scanID3TestFrame(3, "USLT", 0, []byte("\x03eng\x00old")),
		scanID3TestFrame(3, "USLT", 0, []byte("\x03eng\x00new")),
	)
	tags, _, err := scanID3TestRead(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tags.values["TPE1"], []string{"가", "B", "C"}) || !reflect.DeepEqual(tags.values["TIT2"], []string{"AB"}) || !reflect.DeepEqual(tags.values["USLT::eng"], []string{"new"}) {
		t.Fatalf("unexpected raw %#v", tags.values)
	}
}

func TestScanLocalRawID3DateAndGenreTranslation(t *testing.T) {
	for _, version := range []byte{2, 3, 4} {
		t.Run(string(rune('0'+version)), func(t *testing.T) {
			ids := []string{"TYER", "TDAT", "TIME", "TORY", "TCON"}
			if version == 2 {
				ids = []string{"TYE", "TDA", "TIM", "TOR", "TCO"}
			}
			values := []string{"1998", "2107", "1432", "1987", "(17)(8)Rock\x00RX\x00((Custom)\x00255"}
			var frames [][]byte
			for i, key := range ids {
				frames = append(frames, scanID3TestFrame(version, key, 0, append([]byte{0}, []byte(values[i])...)))
			}
			tags, _, err := scanID3TestRead(scanID3TestTag(version, 0, frames...))
			if err != nil {
				t.Fatal(err)
			}
			want := map[string][]string{"TDRC": {"1998-07-21 14:32:00"}, "TDOR": {"1987"}, "TCON": {"Rock", "Jazz", "Remix", "(Custom)", "Unknown"}}
			if !reflect.DeepEqual(tags.values, want) {
				t.Fatalf("raw %#v; want %#v", tags.values, want)
			}
		})
	}
	b := scanID3TestTag(4, 0, scanID3TestFrame(4, "TDRC", 0, []byte("\x032026-1-2T3:4:5\x00invalid")))
	tags, _, err := scanID3TestRead(b)
	if err != nil || !reflect.DeepEqual(tags.values["TDRC"], []string{"2026-01-02 03:04:05", ""}) {
		t.Fatalf("timestamps %#v, %v", tags.values, err)
	}
}

func TestScanLocalRawID3CompressionAndUnsync(t *testing.T) {
	for _, version := range []byte{3, 4} {
		var compressed bytes.Buffer
		z := zlib.NewWriter(&compressed)
		_, _ = z.Write([]byte("\x03first\x00second"))
		_ = z.Close()
		flags := uint16(128)
		prefix := make([]byte, 4)
		binary.BigEndian.PutUint32(prefix, 13)
		if version == 4 {
			flags = 9
			prefix = scanID3TestSafe(13)
		}
		b := scanID3TestTag(version, 0, scanID3TestFrame(version, "TPE1", flags, append(prefix, compressed.Bytes()...)))
		tags, _, err := scanID3TestRead(b)
		if err != nil || !reflect.DeepEqual(tags.values["TPE1"], []string{"first", "second"}) {
			t.Fatalf("version %d: %#v, %v", version, tags.values, err)
		}
	}
	// v2.3 unsynchronizes the complete body, including its frame headers.
	frame := scanID3TestFrame(3, "TIT2", 0, []byte{0, 'A', 255, 224, 'B'})
	frame = bytes.ReplaceAll(frame, []byte{255}, []byte{255, 0})
	tags, _, err := scanID3TestRead(scanID3TestTag(3, 128, frame))
	if err != nil || !reflect.DeepEqual(tags.values["TIT2"], []string{"AÿàB"}) {
		t.Fatalf("global unsync %#v %v", tags.values, err)
	}
	frame = scanID3TestFrame(4, "TIT2", 2, []byte{0, 'A', 255, 0, 224, 'B'})
	tags, _, err = scanID3TestRead(scanID3TestTag(4, 0, frame))
	if err != nil || !reflect.DeepEqual(tags.values["TIT2"], []string{"AÿàB"}) {
		t.Fatalf("frame unsync %#v %v", tags.values, err)
	}
}

type scanID3TestNoPictureRead struct {
	b          []byte
	start, end int64
}

func (r scanID3TestNoPictureRead) ReadAt(p []byte, off int64) (int, error) {
	if off < r.end && off+int64(len(p)) > r.start {
		return 0, errors.New("picture payload was read")
	}
	return bytes.NewReader(r.b).ReadAt(p, off)
}

func TestScanLocalRawID3SkipsArtwork(t *testing.T) {
	picture := scanID3TestFrame(4, "APIC", 0, make([]byte, 3<<20))
	b := scanID3TestTag(4, 0, picture, scanID3TestFrame(4, "TIT2", 0, []byte("\x03after picture")))
	r := &lyricsEmbeddedReader{ctx: context.Background(), r: scanID3TestNoPictureRead{b, 20, int64(10 + len(picture))}, size: int64(len(b))}
	tags := &scanLocalRawTags{}
	if _, err := scanLocalRawID3(r, 0, r.size, tags); err != nil {
		t.Fatal(err)
	}
	if !tags.hasArt || !reflect.DeepEqual(tags.values["TIT2"], []string{"after picture"}) || r.readBytes > 100 {
		t.Fatalf("hasArt=%v raw=%#v read=%d", tags.hasArt, tags.values, r.readBytes)
	}
}

func TestScanLocalRawID3FailureAndBounds(t *testing.T) {
	for _, tc := range []struct {
		name string
		b    []byte
		want error
	}{
		{"invalid utf8", scanID3TestTag(4, 0, scanID3TestFrame(4, "TIT2", 0, []byte{3, 255})), errLyricsEmbeddedMalformed},
		{"encrypted text", scanID3TestTag(4, 0, scanID3TestFrame(4, "TIT2", 4, []byte("\x03x"))), errMediaLegacy},
		{"unknown frame", scanID3TestTag(4, 0, scanID3TestFrame(4, "TZZZ", 0, []byte("\x03x"))), errMediaLegacy},
		{"non-ASCII language", scanID3TestTag(4, 0, scanID3TestFrame(4, "COMM", 0, []byte("\x03éx\x00value"))), errLyricsEmbeddedMalformed},
		{"Unicode numeric genre unsupported", scanID3TestTag(4, 0, scanID3TestFrame(4, "TCON", 0, []byte("\x03١٧"))), errMediaLegacy},
		{"arbitrary integer date unsupported", scanID3TestTag(4, 0, scanID3TestFrame(4, "TDRC", 0, []byte("\x039999999999999999999999"))), errMediaLegacy},
		{"too many text values", scanID3TestTag(4, 0, scanID3TestFrame(4, "TXXX", 0, append([]byte("\x03many\x00"), bytes.Repeat([]byte{0}, 65537)...))), errLyricsEmbeddedBudget},
		{"truncated frame", scanID3TestTag(4, 0, []byte("TIT2\x00\x00\x00\x20\x00\x00\x03x")), errLyricsEmbeddedMalformed},
		{"nonzero tail", scanID3TestTag(4, 0, []byte{0, 1}), errLyricsEmbeddedMalformed},
		{"oversize text", scanID3TestTag(4, 0, scanID3TestFrame(4, "TIT2", 0, append([]byte{3}, bytes.Repeat([]byte{'x'}, lyricsEmbeddedValueLimit)...))), errLyricsEmbeddedBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := scanID3TestRead(tc.b)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error %v; want %v", err, tc.want)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b := scanID3TestTag(4, 0)
	r := &lyricsEmbeddedReader{ctx: ctx, r: bytes.NewReader(b), size: int64(len(b))}
	if _, err := scanLocalRawID3(r, 0, r.size, &scanLocalRawTags{}); !errors.Is(err, context.Canceled) || r.readBytes != 0 {
		t.Fatalf("cancel error %v, read %d", err, r.readBytes)
	}
	// Decoding a valid long UTF-8 value must count Unicode characters.
	text := strings.Repeat("가🎵é", 3000)
	b = scanID3TestTag(4, 0, scanID3TestFrame(4, "TIT2", 0, append([]byte{3}, []byte(text)...)))
	tags, _, err := scanID3TestRead(b)
	if err != nil || len([]rune(tags.values["TIT2"][0])) != 8192 {
		t.Fatalf("unicode bound %v", err)
	}
	// Inflate bounds apply to the decompressed frame, not just its stored size.
	var compressed bytes.Buffer
	z := zlib.NewWriter(&compressed)
	_, _ = io.Copy(z, strings.NewReader("\x03"+strings.Repeat("x", lyricsEmbeddedValueLimit)))
	_ = z.Close()
	b = scanID3TestTag(4, 0, scanID3TestFrame(4, "TIT2", 9, append(scanID3TestSafe(lyricsEmbeddedValueLimit+1), compressed.Bytes()...)))
	_, _, err = scanID3TestRead(b)
	if !errors.Is(err, errLyricsEmbeddedBudget) {
		t.Fatalf("inflate error %v", err)
	}
}

func TestScanLocalRawID3v1AndPrecedence(t *testing.T) {
	footer := make([]byte, 128)
	copy(footer, "TAG")
	copy(footer[3:33], "  Old title  ")
	copy(footer[33:63], "Old artist")
	copy(footer[63:93], "Old album")
	copy(footer[93:97], "1998")
	copy(footer[97:125], "A comment")
	footer[126], footer[127] = 7, 17
	b := append(bytes.Repeat([]byte{255}, 200), footer...)
	r := &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(b), size: int64(len(b))}
	tags := &scanLocalRawTags{}
	if err := scanLocalRawID3v1(r, tags); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"TIT2": {"Old title"}, "TPE1": {"Old artist"}, "TALB": {"Old album"}, "TDRC": {"1998"}, "COMM:ID3v1 Comment:eng": {"A comment"}, "TRCK": {"7"}, "TCON": {"Rock"}}
	if !reflect.DeepEqual(tags.values, want) {
		t.Fatalf("v1 raw %#v; want %#v", tags.values, want)
	}
	prefix := scanID3TestTag(3, 0,
		scanID3TestFrame(3, "TIT2", 0, []byte("\x03New title")),
		scanID3TestFrame(3, "TDAT", 0, []byte("\x002107")),
		scanID3TestFrame(3, "TIME", 0, []byte("\x001432")),
	)
	b = append(append(prefix, bytes.Repeat([]byte{255}, 200)...), footer...)
	r = &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(b), size: int64(len(b))}
	tags = &scanLocalRawTags{}
	if _, err := scanLocalRawID3(r, 0, r.size, tags); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tags.values["TIT2"], []string{"New title"}) || !reflect.DeepEqual(tags.values["TDRC"], []string{"1998-07-21 14:32:00"}) {
		t.Fatalf("v2 precedence and footer date %#v", tags.values)
	}
	// APE's TAG substring must not be mistaken for an ID3v1 marker.
	b = append(bytes.Repeat([]byte{255}, 100), []byte("APETAGEX")...)
	b = append(b, make([]byte, 120)...)
	r = &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(b), size: int64(len(b))}
	tags = &scanLocalRawTags{}
	if err := scanLocalRawID3v1(r, tags); err != nil || len(tags.values) != 0 {
		t.Fatalf("APE footer %#v, %v", tags.values, err)
	}
}
