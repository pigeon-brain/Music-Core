package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func scanTestStage(t *testing.T) *scanRemoteStage {
	t.Helper()
	stage, err := newScanRemoteStage()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stage.close)
	return stage
}

func scanTestStageItems(t *testing.T, stage *scanRemoteStage) []scanRemoteStaged {
	t.Helper()
	if err := stage.writer.Flush(); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(io.NewSectionReader(stage.file, 0, stage.bytes))
	decoder.UseNumber()
	items := []scanRemoteStaged{}
	for {
		var item scanRemoteStaged
		if err := decoder.Decode(&item); errors.Is(err, io.EOF) {
			return items
		} else if err != nil {
			t.Fatal(err)
		}
		items = append(items, item)
	}
}

func scanTestValueError(t *testing.T, err error) {
	t.Helper()
	var failure *scanFailure
	if !errors.As(err, &failure) || failure.kind != "ValueError" {
		t.Fatal("expected a safe scan ValueError", err)
	}
}

func TestScanRemoteStageActualPythonMetadata(t *testing.T) {
	for _, c := range scanRemoteLoadFixture(t).Cases {
		if c.Name != "ordinary" && c.Name != "defaults" && c.Name != "names artists 6" &&
			c.Name != "names artists 9" && c.Name != "nested numeric Unicode revision" {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			var song map[string]any
			if err := tracksDecode([]byte(c.Input), &song); err != nil {
				t.Fatal(err)
			}
			original, _ := json.Marshal(song)
			stage := scanTestStage(t)
			if err := stage.add(c.Library, song); err != nil {
				t.Fatal(err)
			}
			items := scanTestStageItems(t, stage)
			if len(items) != 1 {
				t.Fatal("one source song must produce one staged record")
			}
			item := items[0]
			if item.ID != c.External || item.Skip || item.Revision != c.Revision || item.Search != c.SearchText {
				t.Fatal("staged identity/revision/search differs from actual Python")
			}
			scanRemoteAssertValue(t, item.Tags, c.Tags)
			scanRemoteAssertValue(t, item.Raw, c.Raw)
			group := "album:song:" + c.External
			if album, ok := song["albumId"].(string); ok {
				group = "album:" + album
			}
			digest := sha256.Sum256([]byte(group))
			if item.Group != hex.EncodeToString(digest[:]) {
				t.Fatal("staged grouping does not follow Python albumId/default grouping")
			}
			if c.Name == "defaults" {
				if item.Size != "0" || item.Cover != nil {
					t.Fatal("default size/cover differs from Python")
				}
			} else if item.Size != "9007199254740993" || item.Cover == nil || *item.Cover != "synthetic-cover" {
				t.Fatal("staging lost the big integer size or cover ID")
			}
			if stage.files != 1 || stage.seenCount != 1 || stage.sourceBytes != c.SongBytes {
				t.Fatal("staging counters differ from source song and Python byte budget")
			}
			info, err := stage.file.Stat()
			if err != nil || info.Size() != stage.bytes {
				t.Fatal("staged byte count does not match disk contents", err)
			}
			position := stage.seen[sha256.Sum256([]byte(item.ID))]
			if len(position) != 1 || position[0].offset != 0 || position[0].length != stage.bytes {
				t.Fatal("duplicate lookup did not retain the exact disk record position")
			}
			after, _ := json.Marshal(song)
			if !bytes.Equal(original, after) {
				t.Fatal("staging mutated the source song")
			}
		})
	}
}

func TestScanRemoteStageSizeConversion(t *testing.T) {
	cases := []struct {
		name, raw, expected string
	}{
		{"integer above binary64", "9007199254740993", "9007199254740993"},
		{"integer above uint64", "18446744073709551616", "18446744073709551616"},
		{"large integer", "1" + strings.Repeat("0", 100), "1" + strings.Repeat("0", 100)},
		{"fractional", "1234.875", "1234"}, {"below one", "0.875", "0"},
		{"float rounds above binary64", "9007199254740993.0", "9007199254740992"},
		{"float exponent", "1e23", "99999999999999991611392"},
		{"negative integer", "-1", "0"}, {"negative float", "-1.25", "0"},
		{"negative zero", "-0.0", "0"}, {"numeric string", `"1234"`, "0"},
		{"bool", "true", "0"}, {"null", "null", "0"}, {"array", "[]", "0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var song map[string]any
			if err := tracksDecode([]byte(`{"id":"synthetic","size":`+c.raw+`}`), &song); err != nil {
				t.Fatal(err)
			}
			stage := scanTestStage(t)
			if err := stage.add("library", song); err != nil {
				t.Fatal(err)
			}
			if items := scanTestStageItems(t, stage); len(items) != 1 || items[0].Size != c.expected {
				t.Fatal("remote size differs from Python str(int(number(size) or 0))")
			}
		})
	}
	for _, value := range []any{math.Inf(1), math.NaN(), json.Number("1e309"), true, "1"} {
		if _, err := scanRemoteIntegerString(value); err == nil {
			t.Fatal("integer conversion accepted an unsupported direct value")
		}
	}
}

func TestScanRemoteStageSkippedAndDuplicateIDs(t *testing.T) {
	stage := scanTestStage(t)
	for _, song := range []map[string]any{
		{"id": "directory", "isDir": true, "duration": math.NaN()},
		{"id": "video", "isVideo": "false", "size": math.Inf(1)},
		{"id": "audio", "title": "Audio"},
	} {
		if err := stage.add("library", song); err != nil {
			t.Fatal(err)
		}
	}
	items := scanTestStageItems(t, stage)
	if len(items) != 3 || stage.seenCount != 3 || stage.files != 1 ||
		!items[0].Skip || !items[1].Skip || items[2].Skip || items[0].Tags != nil || items[1].Raw != nil {
		t.Fatal("skipped entries must count as seen IDs without carrying shared metadata")
	}
	count, _ := scanRemoteSongBytes(map[string]any{"id": "audio", "title": "Audio"})
	if stage.sourceBytes != count {
		t.Fatal("skipped metadata was included in Python source byte budget")
	}
	for _, id := range []string{"directory", "video", "audio"} {
		before := stage.bytes
		scanTestValueError(t, stage.add("library", map[string]any{"id": id}))
		if stage.bytes != before || stage.seenCount != 3 || stage.files != 1 || stage.sourceBytes != count {
			t.Fatal("a duplicate entry changed staging counters")
		}
	}
	if len(scanTestStageItems(t, stage)) != 3 {
		t.Fatal("duplicate detection appended a disk record")
	}
}

func TestScanRemoteStageDigestCollisionChecksFullID(t *testing.T) {
	stage := scanTestStage(t)
	if err := stage.add("library", map[string]any{"id": "first"}); err != nil {
		t.Fatal(err)
	}
	// Simulate a hash collision without relying on an actual SHA-256 collision.
	stage.seen[sha256.Sum256([]byte("second"))] = stage.seen[sha256.Sum256([]byte("first"))]
	if err := stage.add("library", map[string]any{"id": "second"}); err != nil {
		t.Fatal("different full IDs were incorrectly treated as duplicates", err)
	}
	scanTestValueError(t, stage.add("library", map[string]any{"id": "second"}))
	if stage.seenCount != 2 || len(scanTestStageItems(t, stage)) != 2 {
		t.Fatal("collision handling changed duplicate/counter behavior")
	}
}

func TestScanRemoteStageMalformedAndNonfiniteInputs(t *testing.T) {
	for _, c := range []struct {
		name string
		song map[string]any
	}{
		{"nil", nil}, {"missing ID", map[string]any{"title": "Song"}},
		{"empty skipped ID", map[string]any{"id": "", "isDir": true}},
		{"nonstring ID", map[string]any{"id": 42}},
		{"overlong Unicode ID", map[string]any{"id": strings.Repeat("🎵", 501)}},
		{"invalid UTF8", map[string]any{"id": "synthetic", "unknown": string([]byte{0xff})}},
		{"native NaN", map[string]any{"id": "synthetic", "duration": math.NaN()}},
		{"native infinity", map[string]any{"id": "synthetic", "size": math.Inf(1)}},
		{"wire infinity", map[string]any{"id": "synthetic", "duration": json.Number("1e309")}},
		{"integer overflow", map[string]any{"id": "synthetic", "size": json.Number("1" + strings.Repeat("0", 309))}},
		{"bitrate float overflow", map[string]any{"id": "synthetic", "bitRate": math.MaxFloat64}},
	} {
		t.Run(c.name, func(t *testing.T) {
			stage := scanTestStage(t)
			scanTestValueError(t, stage.add("library", c.song))
			if stage.bytes != 0 || stage.seenCount != 0 || len(scanTestStageItems(t, stage)) != 0 {
				t.Fatal("rejected metadata appended a staged disk record")
			}
			if stage.files != 0 || stage.sourceBytes != 0 {
				t.Fatal("rejected metadata changed accepted file/source-byte counters")
			}
		})
	}
}

func TestScanRemoteStageDerivedBounds(t *testing.T) {
	song := map[string]any{"id": "synthetic", "title": "Synthetic"}
	probe := scanTestStage(t)
	if err := probe.add("library", song); err != nil {
		t.Fatal(err)
	}
	encodedLength, sourceLength := probe.bytes, probe.sourceBytes
	t.Run("source exact cap", func(t *testing.T) {
		stage := scanTestStage(t)
		stage.sourceBytes = 128<<20 - sourceLength
		if err := stage.add("library", song); err != nil || stage.sourceBytes != 128<<20 {
			t.Fatal("exact Python source-byte cap was not accepted", err)
		}
		scanTestValueError(t, stage.add("library", map[string]any{"id": "second"}))
		if stage.files != 1 || stage.seenCount != 1 || stage.sourceBytes != 128<<20 {
			t.Fatal("source-byte overflow changed accepted counters")
		}
	})
	t.Run("derived exact cap", func(t *testing.T) {
		stage := scanTestStage(t)
		// Inject accounting near the bound without creating a 512 MiB test file.
		stage.bytes = 512<<20 - encodedLength
		if err := stage.add("library", song); err != nil || stage.bytes != 512<<20 {
			t.Fatal("exact derived disk-byte cap was not accepted", err)
		}
	})
	t.Run("derived over cap", func(t *testing.T) {
		stage := scanTestStage(t)
		stage.bytes = 512<<20 - encodedLength + 1
		before := stage.bytes
		scanTestValueError(t, stage.add("library", song))
		if stage.bytes != before || stage.seenCount != 0 || stage.files != 0 || stage.sourceBytes != 0 {
			t.Fatal("derived disk-byte overflow changed accepted staging counters")
		}
		if err := stage.writer.Flush(); err != nil {
			t.Fatal(err)
		}
		if info, err := stage.file.Stat(); err != nil || info.Size() != 0 {
			t.Fatal("derived disk-byte overflow wrote a record", err)
		}
	})
	t.Run("seen count including skipped", func(t *testing.T) {
		stage := scanTestStage(t)
		stage.seenCount = 99999
		if err := stage.add("library", map[string]any{"id": "last-directory", "isDir": true}); err != nil || stage.seenCount != 100000 {
			t.Fatal("100000th ID was not accepted", err)
		}
		scanTestValueError(t, stage.add("library", song))
		if stage.seenCount != 100000 || stage.files != 0 || stage.sourceBytes != 0 {
			t.Fatal("100001st ID changed accepted counters")
		}
	})
}

func TestScanRemoteStageTempfileCleanup(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "accepted input"
		if fail {
			name = "rejected input after accepted input"
		}
		t.Run(name, func(t *testing.T) {
			stage := scanTestStage(t)
			directory, file := stage.directory, stage.file.Name()
			if filepath.Dir(file) != directory || filepath.Base(file) != "metadata.ndjson" {
				t.Fatal("staging file was created outside its dedicated temporary directory")
			}
			if err := stage.add("library", map[string]any{"id": "synthetic"}); err != nil {
				t.Fatal(err)
			}
			if fail {
				scanTestValueError(t, stage.add("library", map[string]any{"id": "rejected", "bitRate": math.MaxFloat64}))
			}
			stage.close()
			if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("staging cleanup retained the directory", err)
			}
			if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("staging cleanup retained the NDJSON file", err)
			}
			if _, err := stage.file.ReadAt(make([]byte, 1), 0); !errors.Is(err, os.ErrClosed) {
				t.Fatal("staging cleanup did not close its file handle", err)
			}
			stage.close() // Deferred cleanup remains safe after an explicit close.
		})
	}
}
