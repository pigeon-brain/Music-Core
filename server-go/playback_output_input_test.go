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

func TestPlaybackOutputTrackLevelReasons(t *testing.T) {
	for _, item := range []struct{ state, reason string }{
		{"loading", "track_level_pending"},
		{"error", "track_level_failed"},
	} {
		t.Run(item.reason, func(t *testing.T) {
			raw := []byte(`{"generation":1,"lease_token":"00000000000000000000000000000000","sequence":1,"transport_revision":1,"state":"` + item.state + `","position":0,"error":"` + item.reason + `"}`)
			report, err := parsePlaybackOutputInput("report", raw)
			if err != nil || report["error"] != item.reason {
				t.Fatalf("expected report reason %q, got %v (%v)", item.reason, report["error"], err)
			}
			if issues := playbackHTTPModelIssues("report", report, []any{"body"}); len(issues) != 0 {
				t.Fatalf("report schema rejected normalized report: %v", issues)
			}
		})
	}
}

func TestPlaybackPrepareTrackLevelInput(t *testing.T) {
	raw := []byte(`{"generation":1,"lease_token":"00000000000000000000000000000000","expected_version":1,"track_level_only":true}`)
	body, err := parsePlaybackOutputInput("prepare", raw)
	if err != nil || body["track_level_only"] != true {
		t.Fatalf("prepare did not retain its track-level mode: %v (%v)", body, err)
	}
	if issues := playbackHTTPModelIssues("prepare", body, []any{"body"}); len(issues) != 0 {
		t.Fatalf("prepare schema rejected track-level mode: %v", issues)
	}
}
