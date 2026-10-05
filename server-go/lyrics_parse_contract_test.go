package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"io"
	"reflect"
	"testing"
)

//go:embed lyrics_fixture.json.gz
var lyricsContractFixture []byte

type lyricsContractCase struct {
	Name, Text         string
	Source             any
	Response, Expected map[string]any
	PythonError        string `json:"python_error"`
	CanonicalSHA256    string `json:"canonical_sha256"`
	WireJSON           string `json:"wire_json"`
	WireSHA256         string `json:"wire_sha256"`
}

func assertLyricsContract(t *testing.T, got map[string]any, err error, test lyricsContractCase) {
	t.Helper()
	if test.PythonError != "" {
		if err == nil {
			t.Fatalf("native helper accepted input that raises actual Python %s", test.PythonError)
		}
		return // Root maps native errors; Python exception names are not HTTP contracts.
	}
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal("lyrics document is not JSON serializable")
	}
	var normalized map[string]any
	if err := tracksDecode(raw, &normalized); err != nil {
		t.Fatal("lyrics document is not valid JSON")
	}
	if !reflect.DeepEqual(normalized, test.Expected) {
		if len(normalized) != len(test.Expected) {
			t.Error("lyrics document fields differ from actual Python")
		}
		for key, expected := range test.Expected {
			if !reflect.DeepEqual(normalized[key], expected) {
				t.Errorf("lyrics %s differs from actual Python", key)
			}
		}
	}
	canonical, err := playbackCompactJSON(got)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(canonical))
	if hex.EncodeToString(digest[:]) != test.CanonicalSHA256 {
		t.Error("canonical document bytes/hash differ from actual Python")
	}
	wire, err := lyricsJSON(got)
	if err != nil {
		t.Fatal(err)
	}
	wireDigest := sha256.Sum256([]byte(wire))
	if wire != test.WireJSON || hex.EncodeToString(wireDigest[:]) != test.WireSHA256 {
		t.Error("wire document bytes/hash differ from actual Python insertion order")
	}
}

func TestLyricsActualPythonContract(t *testing.T) {
	var fixture struct {
		Parse, Remote []lyricsContractCase
	}
	reader, err := gzip.NewReader(bytes.NewReader(lyricsContractFixture))
	if err != nil {
		t.Fatal("invalid compressed actual Python lyrics fixture")
	}
	defer reader.Close()
	const maxFixtureBytes = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(reader, maxFixtureBytes+1))
	if err != nil || len(raw) > maxFixtureBytes {
		t.Fatal("actual Python lyrics fixture exceeds decode limit or is corrupt")
	}
	// tracksDecode uses json.Decoder.UseNumber so large integer and Python
	// float lexemes survive the compressed fixture transport unchanged.
	if tracksDecode(raw, &fixture) != nil {
		t.Fatal("invalid actual Python lyrics fixture")
	}
	for _, test := range fixture.Parse {
		t.Run("parse/"+test.Name, func(t *testing.T) {
			got, err := parseLyrics(test.Text, test.Source)
			assertLyricsContract(t, got, err, test)
		})
	}
	for _, test := range fixture.Remote {
		t.Run("remote/"+test.Name, func(t *testing.T) {
			before, err := json.Marshal(test.Response)
			if err != nil {
				t.Fatal("invalid synthetic provider input")
			}
			got, err := normalizeRemoteLyrics(test.Response)
			assertLyricsContract(t, got, err, test)
			after, err := json.Marshal(test.Response)
			if err != nil || string(before) != string(after) {
				t.Error("normalizer mutated the provider response")
			}
		})
	}
}
