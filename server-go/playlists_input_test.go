package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"strconv"
	"testing"
)

//go:embed playlists_input_fixture.json
var playlistInputs []byte

func TestPlaylistPythonInputs(t *testing.T) {
	var cases []struct {
		Name       string
		Raw        string
		Valid      bool
		Delegated  bool
		Normalized json.RawMessage
		Values     json.RawMessage
	}
	if err := json.Unmarshal(playlistInputs, &cases); err != nil {
		t.Fatal(err)
	}
	for _, item := range cases {
		t.Run(item.Name, func(t *testing.T) {
			raw := []byte(item.Raw)
			before := bytes.Clone(raw)
			input, err := parsePlaylistInput(raw)
			if !bytes.Equal(before, raw) {
				t.Fatal("parser changed the body retained for Python fallback")
			}
			if (err == nil) != (item.Valid && !item.Delegated) {
				t.Fatalf("Python validity %v differs: %v", item.Valid, err)
			}
			if err != nil {
				return
			}
			entries := make([]any, len(input.Entries))
			for i, entry := range input.Entries {
				entries[i] = entry
			}
			var rule any
			if input.Rule != nil {
				rule = input.Rule
			}
			values := map[string]any{"name": input.Name, "kind": input.Kind, "rule": rule, "entries": entries,
				"sort_by": input.SortBy, "limit": json.Number(strconv.Itoa(input.Limit))}
			var expected any
			if err = tracksDecode(item.Values, &expected); err != nil {
				t.Fatal(err)
			}
			actualJSON, err := pythonCompactJSON(values)
			if err != nil {
				t.Fatal(err)
			}
			expectedJSON, err := pythonCompactJSON(expected)
			if err != nil || actualJSON != expectedJSON {
				t.Fatalf("Python storage values differ\nactual: %s\nexpected: %s (%v)", actualJSON, expectedJSON, err)
			}
			var normalized map[string]any
			if err = tracksDecode(item.Normalized, &normalized); err != nil {
				t.Fatal(err)
			}
			var version any
			if input.Version != nil {
				version = json.Number(input.Version.String())
			}
			actualVersion, _ := pythonCompactJSON(version)
			expectedVersion, _ := pythonCompactJSON(normalized["expected_version"])
			if actualVersion != expectedVersion {
				t.Fatalf("Python version differs: %s != %s", actualVersion, expectedVersion)
			}
		})
	}
}
