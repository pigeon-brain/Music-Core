package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"testing"
	"time"
)

//go:embed playback_state_fixture.json
var playbackStateFixtures []byte

// JSON integers stay exact, including arbitrary nested values above 2^53.
// Float/int JSON representations compare numerically, but bools stay distinct.
func playbackFixtureEqual(left, right any) bool {
	if l, ok := left.(json.Number); ok {
		r, ok := right.(json.Number)
		if !ok {
			return false
		}
		ln, lok := new(big.Rat).SetString(string(l))
		rn, rok := new(big.Rat).SetString(string(r))
		return lok && rok && ln.Cmp(rn) == 0
	}
	switch l := left.(type) {
	case map[string]any:
		r, ok := right.(map[string]any)
		if !ok || len(l) != len(r) {
			return false
		}
		for key, value := range l {
			other, exists := r[key]
			if !exists || !playbackFixtureEqual(value, other) {
				return false
			}
		}
		return true
	case []any:
		r, ok := right.([]any)
		if !ok || len(l) != len(r) {
			return false
		}
		for index, value := range l {
			if !playbackFixtureEqual(value, r[index]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(left, right)
	}
}

func TestPlaybackPythonCommandStates(t *testing.T) {
	var cases []struct {
		Name, Now, Detail string
		Row, Payload      map[string]any
		Added             []map[string]any
		NewIDs            []string `json:"new_ids"`
		State             map[string]any
		Valid             bool
		Status            int
		RowQueueRepeats   int `json:"row_queue_repetitions"`
	}
	if err := tracksDecode(playbackStateFixtures, &cases); err != nil {
		t.Fatal(err)
	}
	for _, item := range cases {
		t.Run(item.Name, func(t *testing.T) {
			if item.RowQueueRepeats > 0 {
				prototype, ok := item.Row["queue"].([]any)
				if !ok || len(prototype) != 1 {
					t.Fatal("invalid repeated-row fixture codec")
				}
				queue := make([]any, item.RowQueueRepeats)
				for index := range queue {
					queue[index] = prototype[0]
				}
				item.Row["queue"] = queue
			}
			now, err := time.Parse(time.RFC3339Nano, item.Now)
			if err != nil {
				t.Fatal(err)
			}
			original, _ := json.Marshal(item.Row)
			payload, _ := json.Marshal(item.Payload)
			added, _ := json.Marshal(item.Added)
			used := 0
			newID := func() string {
				if used >= len(item.NewIDs) {
					t.Fatal("engine requested an unexpected playback UUID")
				}
				value := item.NewIDs[used]
				used++
				return value
			}
			shuffle := func(values []map[string]any) {
				for left, right := 0, len(values)-1; left < right; left, right = left+1, right-1 {
					values[left], values[right] = values[right], values[left]
				}
			}
			state, err := applyPlaybackCommand(item.Row, item.Payload, item.Added, now, newID, shuffle)
			after, _ := json.Marshal(item.Row)
			if !bytes.Equal(original, after) {
				t.Fatal("engine mutated its original 31-column row")
			}
			after, _ = json.Marshal(item.Payload)
			if !bytes.Equal(payload, after) {
				t.Fatal("engine mutated its original command payload")
			}
			after, _ = json.Marshal(item.Added)
			if !bytes.Equal(added, after) {
				t.Fatal("engine mutated its original preassigned added entries")
			}
			if used != len(item.NewIDs) {
				t.Fatalf("selection UUID calls differ: %d != %d", used, len(item.NewIDs))
			}
			if !item.Valid {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != item.Status || failure.Error() != item.Detail {
					t.Fatalf("Python error differs: %v; want %d %s", err, item.Status, item.Detail)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			var decoded any
			if err := tracksDecode(raw, &decoded); err != nil {
				t.Fatal(err)
			}
			if !playbackFixtureEqual(decoded, item.State) {
				expected, _ := json.Marshal(item.State)
				t.Fatalf("actual Python command state differs\nactual: %s\nexpected: %s", raw, expected)
			}
			// Editing a returned row or nested queue must not alias its input row.
			state["name"] = "mutated result"
			if config, ok := state["auto_dj"].(map[string]any); ok {
				config["message"] = "mutated result"
				if distribution, ok := config["distribution"].(map[string]any); ok {
					if counts, ok := distribution["counts"].([]any); ok && len(counts) > 0 {
						counts[0] = "mutated result"
					}
				}
			}
			if queue, ok := state["queue"].([]map[string]any); ok && len(queue) > 0 {
				queue[0]["asset_id"] = "mutated result"
			} else if queue, ok := state["queue"].([]any); ok && len(queue) > 0 {
				queue[0].(map[string]any)["asset_id"] = "mutated result"
			}
			after, _ = json.Marshal(item.Row)
			if !bytes.Equal(original, after) {
				t.Fatal("result aliases input row/queue")
			}
		})
	}
}

func TestPlayRetriesCurrentFailureAtReportedPosition(t *testing.T) {
	for _, tc := range []struct {
		name             string
		reportedRevision int64
		reportedEntry    string
		seek             int64
		position         float64
	}{
		{"current failure", 4, "first", 8, 31},
		{"stale revision", 3, "first", 7, 6},
		{"other entry", 4, "second", 7, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queue := []map[string]any{{"id": "first", "asset_id": "a"}, {"id": "second", "asset_id": "b"}}
			row := map[string]any{
				"id": "session", "version": int64(1), "queue": queue, "ordered_ids": []string{}, "current_entry_id": "first", "playback_id": "same-listen",
				"transport_revision": int64(4), "seek_revision": int64(7), "listened_seconds": float64(25),
				"desired_state": "playing", "desired_position": float64(6), "reported_state": "error",
				"reported_entry_id": tc.reportedEntry, "reported_revision": tc.reportedRevision, "reported_position": float64(31),
			}
			state, err := applyPlaybackCommand(row, map[string]any{"action": "play", "expected_version": int64(1)}, nil, time.Now(),
				func() string { t.Fatal("retry changed the listening occurrence"); return "" }, nil)
			if err != nil {
				t.Fatal(err)
			}
			if playbackInteger(state["transport_revision"]) != 5 || playbackInteger(state["seek_revision"]) != tc.seek ||
				state["desired_position"] != tc.position || state["current_entry_id"] != "first" || state["playback_id"] != "same-listen" ||
				state["listened_seconds"] != float64(25) {
				t.Fatalf("unexpected retry state %#v", state)
			}
		})
	}
}
