package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func scanRawTestComments(entries ...string) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, uint32(0))
	binary.Write(&b, binary.LittleEndian, uint32(len(entries)))
	for _, entry := range entries {
		binary.Write(&b, binary.LittleEndian, uint32(len(entry)))
		b.WriteString(entry)
	}
	return b.Bytes()
}

func TestLocalRawVorbis(t *testing.T) {
	b := scanRawTestComments("ARTIST=First", "artist=Second", "TITLE=\xffbad", "no equals", "bad\tkey=omitted", "=empty", "LONG="+strings.Repeat("🎵", 8403))
	r := &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(b), size: int64(len(b))}
	tags := &scanLocalRawTags{}
	if err := scanLocalRawVorbis(r, 0, r.size, false, tags); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tags.values["artist"], []string{"First", "Second"}) || tags.values["title"][0] != "�bad" || tags.values["unknown3"][0] != "no equals" {
		t.Fatalf("lost original comments: %v", tags.values)
	}
	if len(tags.values) != 4 || utf8.RuneCountInString(tags.values["long"][0]) != 8192 {
		t.Fatal("invalid key/truncation boundary")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.ctx = ctx
	if err := scanLocalRawVorbis(r, 0, r.size, false, &scanLocalRawTags{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel swallowed: %v", err)
	}
	for _, invalid := range [][]byte{b[:5], append([]byte{255, 255, 255, 255}, b[4:]...), scanRawTestComments("x=y")} {
		r := &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(invalid), size: int64(len(invalid))}
		if err := scanLocalRawVorbis(r, 0, r.size, true, &scanLocalRawTags{}); err == nil {
			t.Fatal("invalid framing/extent accepted")
		}
	}
}

type scanRawNoPictureRead struct {
	data       []byte
	start, end int64
}

func (r scanRawNoPictureRead) ReadAt(b []byte, offset int64) (int, error) {
	if offset < r.end && offset+int64(len(b)) > r.start {
		return 0, errors.New("picture payload was read")
	}
	return bytes.NewReader(r.data).ReadAt(b, offset)
}

func TestLocalRawPictureSkippedAndBudgets(t *testing.T) {
	key := "metadata_block_picture="
	picture := key + strings.Repeat("A", 3<<20)
	b := scanRawTestComments(picture, "ARTIST=Still present")
	// Only the small key prefix may be read. The 3MiB base64 body is never
	// materialized, and the text tag following it remains available.
	r := &lyricsEmbeddedReader{ctx: context.Background(), r: scanRawNoPictureRead{b, 12 + 256, int64(12 + len(picture))}, size: int64(len(b))}
	tags := &scanLocalRawTags{}
	if err := scanLocalRawVorbis(r, 0, r.size, false, tags); err != nil || !tags.hasArt || tags.values["artist"][0] != "Still present" || len(tags.values) != 1 {
		t.Fatalf("picture skip: %v", err)
	}
	if r.readBytes > 512 {
		t.Fatalf("read picture payload: %d", r.readBytes)
	}
	oversized := scanRawTestComments("TITLE=" + strings.Repeat("a", lyricsEmbeddedValueLimit+1))
	r = &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(oversized), size: int64(len(oversized))}
	if err := scanLocalRawVorbis(r, 0, r.size, false, &scanLocalRawTags{}); !errors.Is(err, errLyricsEmbeddedBudget) {
		t.Fatalf("value budget not enforced: %v", err)
	}
	tags = &scanLocalRawTags{}
	for i := 0; i < 600; i++ {
		if err := tags.put("title", []string{strings.Repeat("a", 8192)}); err != nil {
			if !errors.Is(err, errLyricsEmbeddedBudget) {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("aggregate metadata limit not enforced")
}

func scanRawTestAPE(items ...[]byte) []byte {
	var b bytes.Buffer
	for _, item := range items {
		b.Write(item)
	}
	footer := make([]byte, 32)
	copy(footer, "APETAGEX")
	binary.LittleEndian.PutUint32(footer[8:], 2000)
	binary.LittleEndian.PutUint32(footer[12:], uint32(b.Len()+32))
	binary.LittleEndian.PutUint32(footer[16:], uint32(len(items)))
	b.Write(footer)
	return b.Bytes()
}

func scanRawTestAPEItem(key string, kind uint32, value []byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, uint32(len(value)))
	binary.Write(&b, binary.LittleEndian, kind<<1)
	b.WriteString(key)
	b.WriteByte(0)
	b.Write(value)
	return b.Bytes()
}

func TestLocalRawAPEValuesAndMalformed(t *testing.T) {
	b := scanRawTestAPE(scanRawTestAPEItem("Artist", 0, []byte("obsolete")), scanRawTestAPEItem("ARTIST", 0, []byte("First\x00Second 🎵")), scanRawTestAPEItem("Cover Art (Front)", 1, make([]byte, 3<<20)))
	// A binary cover does not consume the single-value text budget.
	r := &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(b), size: int64(len(b))}
	tags := &scanLocalRawTags{}
	if err := scanLocalRawAPE(r, tags); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tags.values, map[string][]string{"ARTIST": {"First", "Second 🎵"}}) || !tags.hasArt || r.readBytes > 1024 {
		t.Fatal("APE array/last-case/cover skip differs")
	}
	for _, item := range [][]byte{scanRawTestAPEItem("x", 0, []byte("bad key")), scanRawTestAPEItem("ID3", 0, []byte("reserved")), scanRawTestAPEItem("Artist", 3, []byte("reserved kind")), scanRawTestAPEItem("Artist", 0, []byte{255})} {
		b := scanRawTestAPE(item)
		r := &lyricsEmbeddedReader{ctx: context.Background(), r: bytes.NewReader(b), size: int64(len(b))}
		if err := scanLocalRawAPE(r, &scanLocalRawTags{}); err == nil {
			t.Fatal("malformed APE accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.ctx = ctx
	if err := scanLocalRawAPE(r, &scanLocalRawTags{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("APE cancellation: %v", err)
	}
}

func TestLocalRawDescriptorStatAndReadOnly(t *testing.T) {
	name := filepath.Join(t.TempDir(), "synthetic.mp3")
	b := scanID3TestTag(4, 0, scanID3TestFrame(4, "TIT2", 0, []byte("\x03Synthetic")))
	if err := os.WriteFile(name, b, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	size, mtime := scanLocalStat(info)
	file := scanLocalFile{File: f, Size: size, MtimeNS: mtime}
	if _, err := scanReadLocalRaw(context.Background(), file); err != nil {
		t.Fatal(err)
	}
	file.Size = "0"
	if _, err := scanReadLocalRaw(context.Background(), file); err == nil {
		t.Fatal("stale size accepted")
	}
	file.Size = size
	file.MtimeNS = "0"
	if _, err := scanReadLocalRaw(context.Background(), file); err == nil {
		t.Fatal("stale mtime accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanReadLocalRaw(ctx, file); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel not checked before stat")
	}
	if _, err := f.Write([]byte("overwrite")); err == nil {
		t.Fatal("descriptor writable")
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := scanReadLocalRaw(context.Background(), file); err == nil {
		t.Fatal("closed descriptor accepted")
	}
}

func TestLocalRawMetadataCorpus(t *testing.T) {
	directory := os.Getenv("MUSIC_GO_LOCAL_METADATA_CORPUS")
	if directory == "" {
		t.Skip("requires regenerated owned synthetic corpus")
	}
	if !strings.HasPrefix(filepath.Base(directory), "local-metadata-corpus") {
		t.Fatal("owned synthetic corpus required")
	}
	var fixture struct {
		Cases []struct {
			Name, Filename, Format, Status, SHA256 string
			CorrectedRaw                           map[string][]string `json:"corrected_raw"`
			HasArt                                 bool                `json:"corrected_has_embedded_art"`
		}
	}
	manifest, err := os.ReadFile("local_metadata_fixture.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(manifest, &fixture); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, c := range fixture.Cases {
		if c.Filename == "" {
			continue
		}
		t.Run(c.Filename, func(t *testing.T) {
			file, err := root.Open(filepath.FromSlash(c.Filename))
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil || !info.Mode().IsRegular() {
				t.Fatal("synthetic regular file required")
			}
			hash := sha256.New()
			if _, err = io.Copy(hash, file); err != nil {
				t.Fatal(err)
			}
			if hex.EncodeToString(hash.Sum(nil)) != c.SHA256 {
				t.Fatal("regenerated SHA mismatch")
			}
			if _, err = file.Seek(17, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			defer func() {
				position, err := file.Seek(0, io.SeekCurrent)
				if err != nil || position != 17 {
					t.Error("metadata changed caller seek offset")
				}
				if _, err = file.Seek(0, io.SeekStart); err != nil {
					t.Error(err)
					return
				}
				hash.Reset()
				if _, err = io.Copy(hash, file); err != nil {
					t.Error(err)
					return
				}
				if hex.EncodeToString(hash.Sum(nil)) != c.SHA256 {
					t.Error("synthetic original modified")
				}
			}()
			size, mtime := scanLocalStat(info)
			tags, err := scanReadLocalRaw(context.Background(), scanLocalFile{Relative: c.Filename, File: file, Size: size, MtimeNS: mtime})
			if c.Status == "error" {
				if err == nil {
					t.Fatal("invalid synthetic audio accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(tags.values, c.CorrectedRaw) {
				for key, expected := range c.CorrectedRaw {
					if !reflect.DeepEqual(tags.values[key], expected) {
						t.Errorf("raw %q differs: actual count %d expected count %d", key, len(tags.values[key]), len(expected))
					}
				}
				for key := range tags.values {
					if _, ok := c.CorrectedRaw[key]; !ok {
						t.Errorf("extra raw key %q", key)
					}
				}
			}
			if tags.hasArt != c.HasArt {
				t.Errorf("cover presence got %v want %v", tags.hasArt, c.HasArt)
			}
		})
	}
}
