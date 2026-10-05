package main

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

//go:embed artwork_actions_input_fixture.json
var artworkActionInputs []byte

func TestArtworkActionPythonInputs(t *testing.T) {
	var cases []struct {
		Name, Raw               string
		RawB64                  string `json:"raw_b64"`
		Cover, Valid, Delegated bool
		Normalized              struct {
			Expected      int64 `json:"expected_version"`
			Hidden, Reset bool
			Filename      *string
			Content       *string `json:"content_base64"`
		}
	}
	// Delegated integers may exceed int64; their normalized model is omitted.
	if err := json.Unmarshal(artworkActionInputs, &cases); err != nil {
		t.Fatal(err)
	}
	for _, item := range cases {
		t.Run(item.Name, func(t *testing.T) {
			raw := []byte(item.Raw)
			if item.RawB64 != "" {
				var err error
				raw, err = base64.StdEncoding.DecodeString(item.RawB64)
				if err != nil {
					t.Fatal(err)
				}
			}
			before := bytes.Clone(raw)
			input, err := parseArtworkActionInput(raw, item.Cover)
			if !bytes.Equal(before, raw) {
				t.Fatal("parser changed the body retained for Python fallback")
			}
			if (err == nil) != (item.Valid && !item.Delegated) {
				t.Fatalf("Python validity %v, delegated %v differs: %v", item.Valid, item.Delegated, err)
			}
			if err == nil {
				want := artworkActionInput{expected: item.Normalized.Expected, hidden: item.Normalized.Hidden,
					reset: item.Normalized.Reset, filename: item.Normalized.Filename, content: item.Normalized.Content}
				if !reflect.DeepEqual(input, want) {
					t.Fatalf("normalized input differs: got %+v, want %+v", input, want)
				}
			}
		})
	}
}

func TestArtworkActionContentLength(t *testing.T) {
	// The fixture generator checks these same limits against the real CoverInput
	// without storing a 45 MiB JSON fixture in the repository.
	const maximum = 44_739_244
	for _, item := range []struct {
		name   string
		ascii  int
		suffix string
		valid  bool
	}{
		{"maximum ASCII", maximum, "", true},
		{"maximum Python codepoints", maximum - 1, "🎵", true},
		{"too many Python codepoints", maximum, "🎵", false},
	} {
		t.Run(item.name, func(t *testing.T) {
			raw := []byte(`{"expected_version":0,"content_base64":"` + strings.Repeat("A", item.ascii) + item.suffix + `"}`)
			_, err := parseArtworkActionInput(raw, true)
			if (err == nil) != item.valid {
				t.Fatalf("content validity %v differs: %v", item.valid, err)
			}
		})
	}
}
