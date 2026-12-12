package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

//go:embed playback_output_fixture.json
var playbackOutputFixtures []byte

func TestPlaybackOutputPythonStates(t *testing.T) {
	var cases []struct {
		Kind, Name, Now, Detail string
		Row, Payload, Result    map[string]any
		Duration                any
		Exists, Valid           bool
		Status                  int
		Events                  []map[string]any
		NewIDs                  []string `json:"new_ids"`
	}
	if err := tracksDecode(playbackOutputFixtures, &cases); err != nil {
		t.Fatal(err)
	}
	for _, item := range cases {
		t.Run(item.Name, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339Nano, item.Now)
			if err != nil {
				t.Fatal(err)
			}
			original, _ := json.Marshal(item.Row)
			used := 0
			newID := func() string {
				if used >= len(item.NewIDs) {
					t.Fatal("unexpected UUID request")
				}
				id := item.NewIDs[used]
				used++
				return id
			}
			shuffle := func(entries []map[string]any) {
				for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
					entries[i], entries[j] = entries[j], entries[i]
				}
			}
			var result map[string]any
			events := []map[string]any{}
			switch item.Kind {
			case "claim":
				var state map[string]any
				state, err = playbackClaimState(item.Row, item.Payload, []byte("synthetic-output-secret"), now)
				if err == nil {
					version := playbackInteger(item.Row["version"]) + 1
					state["version"], state["updated_at"] = version, playbackStamp(now)
					receipt := map[string]any{"command_id": item.Payload["command_id"], "action": "claim_output", "applied_version": version, "output_generation": state["output_generation"]}
					token, remaining := playbackClaimLease(state, receipt, item.Payload, []byte("synthetic-output-secret"), now)
					result = map[string]any{"session": state, "receipt": receipt, "duplicate": false, "lease_token": token, "lease_seconds": remaining}
				}
			case "report":
				var state map[string]any
				var accepted, event bool
				state, accepted, event, err = playbackReportState(item.Row, item.Payload, item.Duration, item.Exists, now, newID, shuffle)
				if err == nil {
					remaining := float64(playbackLeaseSeconds)
					if !accepted {
						state = item.Row
						remaining = playbackLeaseRemaining(item.Row, now)
					}
					result = map[string]any{"session": state, "accepted": accepted, "lease_seconds": remaining}
					if event {
						position, _ := playbackNumber(item.Payload["position"])
						listened, _, listenErr := playbackListening(item.Row, position, float64(now.UnixMicro())/1e6, item.Payload["state"] == "ended", item.Duration, item.Exists)
						if listenErr != nil {
							t.Fatal(listenErr)
						}
						events = append(events, map[string]any{"event_id": item.Row["playback_id"], "user_id": item.Row["owner_id"], "recording_id": "00000000-0000-0000-0000-0000000000c9", "source": "core-browser-endpoint", "session_id": item.Row["id"], "played_at": item.Row["playback_started_at"], "listened_seconds": listened})
					}
				}
			case "recover":
				state := item.Row
				if item.Row["output_id"] != nil {
					state = playbackRecoverState(item.Row, now)
				}
				result = map[string]any{"session": state}
			default:
				t.Fatal("unknown fixture")
			}
			if item.Valid {
				if err != nil {
					t.Fatalf("Python valid; Go error: %v", err)
				}
				actual, _ := json.Marshal(result)
				var normalized map[string]any
				if err = tracksDecode(actual, &normalized); err != nil {
					t.Fatal(err)
				}
				if !playbackFixtureEqual(item.Result, normalized) {
					t.Fatalf("output differs\nexpected=%s\nactual=%s", mustJSON(item.Result), actual)
				}
				actualEvents, _ := json.Marshal(events)
				var normalizedEvents []map[string]any
				if err = tracksDecode(actualEvents, &normalizedEvents); err != nil {
					t.Fatal(err)
				}
				if len(item.Events) != len(normalizedEvents) {
					t.Fatal("listen event count differs")
				}
				for i := range item.Events {
					if !playbackFixtureEqual(item.Events[i], normalizedEvents[i]) {
						t.Fatal("listen event payload differs")
					}
				}
			} else {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != item.Status || failure.Message != item.Detail {
					t.Fatalf("expected %d %s; received %v", item.Status, item.Detail, err)
				}
			}
			if used != len(item.NewIDs) {
				t.Fatal("UUID use differs")
			}
			after, _ := json.Marshal(item.Row)
			if string(original) != string(after) {
				t.Fatal("input session mutated")
			}
		})
	}
}

func TestPlaybackFenceLargeIntegers(t *testing.T) {
	for _, counter := range []json.Number{"9223372036854775808", "18446744073709551617", "9007199254740993"} {
		if playbackIntegerEqual(counter, int64(1)) || playbackIntegerEqual(counter, int64(0)) {
			t.Fatal("large input became a valid fence")
		}
		comparison, valid := playbackIntegerCompare(counter, int64(1))
		if !valid || comparison <= 0 {
			t.Fatal("large integer ordering lost")
		}
	}
}

func mustJSON(value any) string { raw, _ := json.Marshal(value); return string(raw) }

func TestPlaybackClaimReconnectKeepsCursorAndCanOnlyPark(t *testing.T) {
	const raw = `{"command_id":"00000000-0000-4000-8000-000000000004","client_id":"00000000-0000-4000-8000-000000000005","label":"Fixture","expected_version":3,"reconnect":{"position":42.25,"paused":false}}`
	body, err := parsePlaybackOutputInput("claim", []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	row := map[string]any{"id": "session", "version": 3, "current_entry_id": "a", "playback_id": "b",
		"desired_state": "paused", "output_id": body["client_id"], "lease_digest": "expired",
		"lease_until": float64(999), "transport_revision": 5, "seek_revision": 4, "output_generation": 2}
	result, err := playbackClaimState(row, body, []byte("synthetic-key"), now)
	if err != nil || result["desired_position"] != json.Number("42.25") || result["desired_state"] != "paused" ||
		result["playback_id"] != row["playback_id"] || result["current_entry_id"] != row["current_entry_id"] {
		t.Fatalf("incorrect paused reconnect: %v %v", result, err)
	}
	row["desired_state"] = "playing"
	body["reconnect"].(map[string]any)["paused"] = true
	result, err = playbackClaimState(row, body, []byte("synthetic-key"), now)
	if err != nil || result["desired_state"] != "paused" {
		t.Fatalf("local pause lost: %v %v", result, err)
	}
	for _, unsafe := range []map[string]any{{"output_id": "other"}, {"lease_until": float64(1001)}, {"version": 4}} {
		changed := playbackClone(row).(map[string]any)
		for key, value := range unsafe {
			changed[key] = value
		}
		if _, err := playbackClaimState(changed, body, []byte("synthetic-key"), now); err == nil {
			t.Fatalf("reconnect accepted a different or live output: %v", unsafe)
		}
	}
}
