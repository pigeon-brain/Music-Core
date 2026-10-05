package main

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"testing"
)

//go:embed playback_output_input_fixture.json
var playbackOutputInputs []byte

func TestPlaybackOutputPythonInputs(t *testing.T) {
	var cases []struct {
		Name, Kind, Raw, Action, Hash string
		RawB64                        string `json:"raw_b64"`
		Valid, Delegated              bool
		Normalized                    json.RawMessage
	}
	if err := json.Unmarshal(playbackOutputInputs, &cases); err != nil {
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
			payload, err := parsePlaybackOutputInput(item.Kind, raw)
			if !bytes.Equal(raw, before) {
				t.Fatal("parser modified bytes retained for Python fallback")
			}
			if (err == nil) != (item.Valid && !item.Delegated) {
				t.Fatalf("Python valid=%v delegated=%v differs: %v", item.Valid, item.Delegated, err)
			}
			if err != nil {
				if payload != nil {
					t.Fatal("invalid input returned a partial payload")
				}
				return
			}
			var expected map[string]any
			if err = tracksDecode(item.Normalized, &expected); err != nil {
				t.Fatal(err)
			}
			actualJSON, err := playbackCompactJSON(payload)
			if err != nil {
				t.Fatal(err)
			}
			expectedJSON, err := playbackCompactJSON(expected)
			if err != nil || actualJSON != expectedJSON {
				t.Fatalf("normalized Python payload differs\nactual: %s\nexpected: %s (%v)", actualJSON, expectedJSON, err)
			}
			if item.Hash != "" {
				hash, err := playbackIdentityHash(item.Action, payload)
				if err != nil || hash != item.Hash {
					t.Fatalf("Python receipt hash differs: got %s want %s (%v)", hash, item.Hash, err)
				}
				afterJSON, err := playbackCompactJSON(payload)
				if err != nil || afterJSON != actualJSON {
					t.Fatal("receipt normalization mutated the output payload")
				}
			}
		})
	}
}
