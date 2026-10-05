package main

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
)

type scanRemoteMetadataFixture struct {
	Cases []struct {
		Name, Input, Library, External, Revision string
		RevisionJSON                             string `json:"revision_json"`
		SearchText                               string `json:"search_text"`
		Valid, Skip                              bool
		WireUnsupported                          bool `json:"wire_unsupported"`
		TagsUnsupported                          bool `json:"tags_unsupported"`
		RawUnsupported                           bool `json:"raw_unsupported"`
		Tags, Raw                                json.RawMessage
		SongBytes                                int `json:"song_bytes"`
	}
	Texts   []struct{ Name, Input, Fallback, Expected string }
	Numbers []struct {
		Name, Input     string
		Valid           bool
		WireUnsupported bool `json:"wire_unsupported"`
		Expected        json.RawMessage
	}
}

func scanRemoteLoadFixture(t *testing.T) scanRemoteMetadataFixture {
	t.Helper()
	raw, err := os.ReadFile("scan_remote_metadata_fixture.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture scanRemoteMetadataFixture
	if err = json.Unmarshal(raw, &fixture); err != nil || len(fixture.Cases) < 350 {
		t.Fatal("invalid actual Python remote metadata fixture", err)
	}
	return fixture
}

func scanRemoteAssertValue(t *testing.T, actual any, expected json.RawMessage) {
	t.Helper()
	var value any
	if err := tracksDecode(expected, &value); err != nil {
		t.Fatal("invalid Python expected JSON", err)
	}
	want, err := scanRemoteJSON(value)
	if err != nil {
		t.Fatal("invalid Python expected value", err)
	}
	got, err := scanRemoteJSON(actual)
	if err != nil || got != want {
		t.Fatalf("Go metadata differs from actual Python: %v\ngot: %s\nwant: %s", err, got, want)
	}
}

func TestScanRemoteActualPythonMetadata(t *testing.T) {
	fixture := scanRemoteLoadFixture(t)
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var value any
			if !documentJSONUnicode([]byte(c.Input)) || tracksDecode([]byte(c.Input), &value) != nil {
				if c.Valid && !c.WireUnsupported {
					t.Fatal("supported Python input could not decode")
				}
				return
			}
			song, _ := value.(map[string]any)
			before, _ := json.Marshal(song)
			tags, raw, skip, err := scanRemoteMetadata(song)
			if (err == nil) != c.Valid || err == nil && skip != c.Skip {
				t.Fatal("metadata validation/skip differs from Python", err)
			}
			if err != nil || skip {
				if tags != nil || raw != nil {
					t.Fatal("failed/skipped metadata returned staged content")
				}
				return
			}
			if c.TagsUnsupported {
				value, ok := tags["bitrate"].(float64)
				if !ok || !math.IsInf(value, 1) {
					t.Fatal("Python overflowing float bitrate was silently changed")
				}
			} else {
				scanRemoteAssertValue(t, tags, c.Tags)
			}
			search, searchErr := scanRemoteSearchText(tags)
			if searchErr != nil || search != c.SearchText {
				t.Fatal("search text differs from actual Python tag order/str/NFKC/casefold", searchErr)
			}
			revision, revisionErr := scanRemoteRevision(c.Library, c.External, raw)
			songBytes, byteErr := scanRemoteSongBytes(song)
			if c.RawUnsupported {
				if revisionErr == nil || revision != "" || byteErr == nil || songBytes != 0 {
					t.Fatal("unsupported raw numeric boundary was accepted")
				}
			} else {
				scanRemoteAssertValue(t, raw, c.Raw)
				if revisionErr != nil || revision != c.Revision {
					t.Fatal("metadata revision differs from actual Python SHA-256", revisionErr)
				}
				serialized, jsonErr := scanRemoteJSON([]any{c.Library, c.External, raw})
				if jsonErr != nil || serialized != c.RevisionJSON {
					t.Fatal("revision JSON bytes differ from actual Python default separators", jsonErr)
				}
				if byteErr != nil || songBytes != c.SongBytes {
					t.Fatal("song JSON byte budget differs from actual Python", byteErr)
				}
			}
			after, _ := json.Marshal(song)
			if !bytes.Equal(before, after) {
				t.Fatal("metadata conversion mutated the source song")
			}
		})
	}
}

func TestScanRemoteActualPythonHelpers(t *testing.T) {
	fixture := scanRemoteLoadFixture(t)
	for _, c := range fixture.Texts {
		t.Run(c.Name, func(t *testing.T) {
			var value any
			if err := tracksDecode([]byte(c.Input), &value); err != nil {
				t.Fatal(err)
			}
			if got := scanRemoteText(value, c.Fallback); got != c.Expected {
				t.Fatal("text truncation/default differs from actual Python")
			}
		})
	}
	for _, c := range fixture.Numbers {
		t.Run(c.Name, func(t *testing.T) {
			var value any
			if err := tracksDecode([]byte(c.Input), &value); err != nil {
				if !c.WireUnsupported {
					t.Fatal(err)
				}
				return
			}
			got, err := scanRemoteNumber(value)
			if (err == nil) != c.Valid {
				t.Fatal("number finite/type validation differs from Python", err)
			}
			if err == nil {
				scanRemoteAssertValue(t, got, c.Expected)
			}
		})
	}
}

func TestScanRemoteNativeNonfiniteAndUnicodeBoundary(t *testing.T) {
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		song := map[string]any{"id": "synthetic", "duration": value, "coverArt": value}
		tags, raw, skip, err := scanRemoteMetadata(song)
		if err != nil || skip || tags["duration"] != nil || tags["has_embedded_art"] != true {
			t.Fatal("native nonfinite number/truth differs from Python", err)
		}
		if value, err := scanRemoteRevision("synthetic-library", "synthetic", raw); err == nil || value != "" {
			t.Fatal("native nonfinite raw was hashed")
		}
	}
	for _, value := range []any{float64(-0.0), int(2), int64(3), false, "3"} {
		if _, err := scanRemoteNumber(value); err != nil {
			t.Fatal("supported native number errored", err)
		}
	}
	for _, raw := range []map[string]any{{"bad": string([]byte{0xff})}, {string([]byte{0xff}): true},
		{"bad": json.Number("1e309")}, {"bad": json.Number(strings.Repeat("1", 4301))}} {
		if value, err := scanRemoteRevision("synthetic", "synthetic", raw); err == nil || value != "" {
			t.Fatal("unsupported raw JSON boundary was accepted")
		}
	}
}

func TestScanRemoteUserStateCannotChangeMetadataRevision(t *testing.T) {
	song := map[string]any{"id": "synthetic", "title": "Track"}
	_, raw, _, err := scanRemoteMetadata(song)
	if err != nil {
		t.Fatal(err)
	}
	before, err := scanRemoteRevision("library", "synthetic", raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"starred", "userRating", "averageRating", "playCount", "played", "bookmarkPosition"} {
		song[key] = map[string]any{"private": "synthetic"}
	}
	_, raw, _, err = scanRemoteMetadata(song)
	if err != nil {
		t.Fatal(err)
	}
	after, err := scanRemoteRevision("library", "synthetic", raw)
	if err != nil || before != after {
		t.Fatal("per-user API state changed shared metadata revision", err)
	}
	song["created"] = "2026-01-01T00:00:00Z"
	_, raw, _, _ = scanRemoteMetadata(song)
	changed, err := scanRemoteRevision("library", "synthetic", raw)
	if err != nil || changed == after {
		t.Fatal("source metadata timestamp did not change revision", err)
	}
}
