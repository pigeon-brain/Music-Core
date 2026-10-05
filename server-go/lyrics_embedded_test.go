package main

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lyricsEmbeddedTestFile(t *testing.T, data []byte) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "synthetic-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(data); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func lyricsEmbeddedTestSyncsafe(n int) []byte {
	return []byte{byte(n>>21) & 127, byte(n>>14) & 127, byte(n>>7) & 127, byte(n) & 127}
}
func lyricsEmbeddedTestID3(frames ...[]byte) []byte {
	body := bytes.Join(frames, nil)
	return append(append([]byte{'I', 'D', '3', 4, 0, 0}, lyricsEmbeddedTestSyncsafe(len(body))...), body...)
}
func lyricsEmbeddedTestFrame(key string, payload []byte) []byte {
	h := append([]byte(key), lyricsEmbeddedTestSyncsafe(len(payload))...)
	h = append(h, 0, 0)
	return append(h, payload...)
}

func TestLyricsEmbeddedOrderingAndOwnership(t *testing.T) {
	data := lyricsEmbeddedTestID3(lyricsEmbeddedTestFrame("USLT", []byte("\x03engz\x00later")), lyricsEmbeddedTestFrame("USLT", []byte("\x03engA\x00[00:01]first")))
	f := lyricsEmbeddedTestFile(t, data)
	if _, err := f.Seek(7, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	doc, err := lyricsEmbedded(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if doc["text"] != "first" || doc["synced"] != true {
		t.Fatalf("unexpected lyric selection: %#v", doc)
	}
	if at, err := f.Seek(0, io.SeekCurrent); err != nil || at != 7 {
		t.Fatalf("caller FD offset changed: %d %v", at, err)
	}
	if _, err = f.Stat(); err != nil {
		t.Fatal("reader closed caller FD")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = lyricsEmbedded(ctx, f); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}

func TestLyricsEmbeddedBoundsAndArtworkSkip(t *testing.T) {
	// A sparse 32 MiB picture is skipped by extent, not allocated/read. The
	// cumulative read budget is smaller, making an accidental read observable.
	f := lyricsEmbeddedTestFile(t, nil)
	artSize := 32 << 20
	lyric := lyricsEmbeddedTestFrame("USLT", []byte("\x03eng\x00after cover"))
	bodySize := 10 + artSize + len(lyric)
	header := append([]byte{'I', 'D', '3', 4, 0, 0}, lyricsEmbeddedTestSyncsafe(bodySize)...)
	header = append(header, []byte("APIC")...)
	header = append(header, lyricsEmbeddedTestSyncsafe(artSize)...)
	header = append(header, 0, 0)
	if _, err := f.WriteAt(header, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(lyric, int64(20+artSize)); err != nil {
		t.Fatal(err)
	}
	doc, err := lyricsEmbedded(context.Background(), f)
	if err != nil || doc["text"] != "after cover" {
		t.Fatalf("artwork was not skipped: %v", err)
	}
	r := &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(nil), size: 1 << 62}
	if _, err = r.read(0, lyricsEmbeddedValueLimit+1); !errors.Is(err, errLyricsEmbeddedBudget) {
		t.Fatalf("unbounded allocation: %v", err)
	}
	if _, err = r.read(1<<62, 1); !errors.Is(err, errLyricsEmbeddedMalformed) {
		t.Fatalf("offset overflow: %v", err)
	}
	var compressed bytes.Buffer
	z := zlib.NewWriter(&compressed)
	_, _ = z.Write(bytes.Repeat([]byte("x"), lyricsEmbeddedValueLimit+1))
	_ = z.Close()
	packed := append([]byte{0, 0, 0, 0}, compressed.Bytes()...)
	if _, err = lyricsID3Payload(packed, 4, 0, 9); !errors.Is(err, errLyricsEmbeddedBudget) {
		t.Fatalf("decompression budget: %v", err)
	}
	bad := lyricsEmbeddedTestFile(t, []byte("WXYZ synthetic malformed audio"))
	doc, err = lyricsEmbedded(context.Background(), bad)
	if err != nil || doc["source"] != nil || doc["text"] != "" {
		t.Fatal("unknown malformed audio must be empty")
	}
}

func TestLyricsEmbeddedManyVorbisValues(t *testing.T) {
	var data bytes.Buffer
	_ = binary.Write(&data, binary.LittleEndian, uint32(0))
	_ = binary.Write(&data, binary.LittleEndian, uint32(10000))
	for i := 0; i < 10000; i++ {
		comment := []byte("LYRICS=x")
		_ = binary.Write(&data, binary.LittleEndian, uint32(len(comment)))
		data.Write(comment)
	}
	r := &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(data.Bytes()), size: int64(data.Len())}
	tags := &lyricsEmbeddedTags{}
	if err := r.vorbis(0, r.size, false, tags); err != nil {
		t.Fatal(err)
	}
	if len(tags.values) != 1 || len(tags.values[0].parts) != 10000 {
		t.Fatal("duplicate value order/storage lost")
	}
	doc, err := tags.document()
	if err != nil || doc["text"] != strings.TrimSuffix(strings.Repeat("x\n", 10000), "\n") {
		t.Fatal("duplicate values not joined in file order")
	}
}

func TestLyricsEmbeddedPacketExtentBoundaries(t *testing.T) {
	// Physical Ogg page headers leave gaps between payload extents. A late read
	// and a cross-page read must see only the virtual packet's contiguous bytes.
	var physical, expected []byte
	packet := &lyricsEmbeddedPacket{}
	for i := 0; i < 4096; i++ {
		physical = append(physical, 0xff, 0xfe)
		data := []byte{byte(i >> 8), byte(i), byte(i ^ 0x55)}
		packet.extents = append(packet.extents, lyricsEmbeddedExtent{virtual: int64(len(expected)), offset: int64(len(physical)), size: int64(len(data))})
		physical = append(physical, data...)
		expected = append(expected, data...)
	}
	packet.source = &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(physical), size: int64(len(physical))}
	for _, offset := range []int{0, 2, 3, len(expected) - 17, len(expected) - 1, len(expected)} {
		out := make([]byte, 11)
		n, err := packet.ReadAt(out, int64(offset))
		want := min(len(out), len(expected)-offset)
		if n != want || !bytes.Equal(out[:n], expected[offset:offset+want]) {
			t.Fatalf("extent boundary changed bytes at %d", offset)
		}
		if want < len(out) && !errors.Is(err, io.EOF) || want == len(out) && err != nil {
			t.Fatalf("extent boundary error at %d: %v", offset, err)
		}
	}
}

func TestLyricsEmbeddedPythonCorpus(t *testing.T) {
	path := os.Getenv("GO_LYRICS_EMBEDDED_FIXTURE")
	if path == "" {
		t.Skip("synthetic Mutagen/FFmpeg corpus is generated by the isolated harness")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Directory string `json:"directory"`
		Cases     []struct {
			Name     string         `json:"name"`
			File     string         `json:"file"`
			Expected map[string]any `json:"expected"`
			Hash     string         `json:"sha256"`
			Legacy   bool           `json:"legacy"`
		} `json:"cases"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err = decoder.Decode(&fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("empty fixture")
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name+"_"+filepath.Ext(c.File), func(t *testing.T) {
			if filepath.Base(c.File) != c.File {
				t.Fatal("invalid synthetic fixture filename")
			}
			f, err := os.Open(filepath.Join(fixture.Directory, c.File))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			doc, err := lyricsEmbedded(context.Background(), f)
			if c.Legacy {
				if c.Expected["text"] == "" || !errors.Is(err, errMediaLegacy) {
					t.Fatalf("known lyric boundary must be explicit legacy: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			actual, err := offlineManifestJSON(doc)
			if err != nil {
				t.Fatal(err)
			}
			expected, err := offlineManifestJSON(c.Expected)
			if err != nil {
				t.Fatal(err)
			}
			if actual != expected {
				t.Fatalf("Python document mismatch: got %s; expected %s", lyricsBound(actual, 512), lyricsBound(expected, 512))
			}
			digest := sha256.Sum256([]byte(actual))
			if hex.EncodeToString(digest[:]) != c.Hash {
				t.Fatal("Python canonical hash mismatch")
			}
		})
	}
}
