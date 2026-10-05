package main

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"testing"
)

//go:embed playback_input_fixture.json
var playbackInputs []byte

func TestPlaybackPythonInputs(t *testing.T) {
	var cases []struct {
		Name, Kind, Raw, Hash string
		RawB64                string `json:"raw_b64"`
		RepeatAssets          int    `json:"repeat_assets"`
		Valid, Delegated      bool
		Normalized            json.RawMessage
	}
	if err := json.Unmarshal(playbackInputs, &cases); err != nil {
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
			expand := func(value map[string]any) {
				if item.RepeatAssets == 0 {
					return
				}
				source := value["source"].(map[string]any)
				first := source["asset_ids"].([]any)[0]
				ids := make([]any, item.RepeatAssets)
				for i := range ids {
					ids[i] = first
				}
				source["asset_ids"] = ids
			}
			if item.RepeatAssets != 0 {
				var value map[string]any
				if err := tracksDecode(raw, &value); err != nil {
					t.Fatal(err)
				}
				expand(value)
				var err error
				raw, err = json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
			}
			before := bytes.Clone(raw)
			var payload map[string]any
			var command playbackCommand
			var err error
			if item.Kind == "session" {
				var id, name string
				id, name, err = parsePlaybackNewSession(raw)
				payload = map[string]any{"id": id, "name": name}
			} else {
				command, err = parsePlaybackCommand(raw)
				payload = command.Payload
			}
			if !bytes.Equal(raw, before) {
				t.Fatal("parser modified bytes retained for Python fallback")
			}
			if (err == nil) != (item.Valid && !item.Delegated) {
				t.Fatalf("Python valid=%v delegated=%v differs: %v", item.Valid, item.Delegated, err)
			}
			if err != nil {
				return
			}
			var expected map[string]any
			if err = tracksDecode(item.Normalized, &expected); err != nil {
				t.Fatal(err)
			}
			expand(expected)
			actualJSON, err := playbackCompactJSON(payload)
			if err != nil {
				t.Fatal(err)
			}
			expectedJSON, err := playbackCompactJSON(expected)
			if err != nil || actualJSON != expectedJSON {
				t.Fatalf("normalized Python payload differs\nactual: %s\nexpected: %s (%v)", actualJSON, expectedJSON, err)
			}
			if item.Kind == "command" {
				version, ok := new(big.Int).SetString(string(expected["expected_version"].(json.Number)), 10)
				versionMatches := ok && (!version.IsInt64() && command.ExpectedVersion == -1 || version.IsInt64() && version.Int64() == command.ExpectedVersion)
				if command.Action != expected["action"] || command.CommandID != expected["command_id"] || !versionMatches {
					t.Fatal("command identity fields differ from normalized payload")
				}
				hash, err := playbackCommandHash(command)
				if err != nil || hash != item.Hash {
					t.Fatalf("Python receipt hash differs: got %s want %s (%v)", hash, item.Hash, err)
				}
				afterJSON, err := playbackCompactJSON(command.Payload)
				if err != nil || afterJSON != actualJSON {
					t.Fatal("receipt normalization mutated the command payload")
				}
			}
		})
	}
}
