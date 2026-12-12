package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestAutoDJAdditionRetentionAndReconfigure(t *testing.T) {
	now := time.Date(2026, 11, 15, 1, 0, 0, 0, time.UTC)
	id := func(n int) string { return fmt.Sprintf("f0000000-0000-4000-8000-%012d", n) }
	manual := map[string]any{"id": id(1), "asset_id": id(2)}
	row := playbackNewRow(id(3), "synthetic-owner", "Session", id(4), now)
	queue := []map[string]any{manual}
	items := []any{}
	for i := range autoDJRepeatExclusionLimit + 5 {
		asset := id(10000 + i)
		queue = append(queue, map[string]any{"id": id(20000 + i), "asset_id": asset})
		items = append(items, map[string]any{"track": map[string]any{"id": asset, "recording_id": id(30000 + i)}, "method": "metadata"})
	}
	config := map[string]any{}
	row["auto_dj"], row["queue"] = config, queue
	if err := recordAutoDJAdditions(row, items, now); err != nil {
		t.Fatal(err)
	}
	history := recentAutoDJValues(config, "addition_history", autoDJAdditionHistoryLimit)
	if len(history) != autoDJAdditionHistoryLimit || row["queue"].([]map[string]any)[0]["id"] != manual["id"] {
		t.Fatal("history bounds altered the manual entry or recorded the wrong count")
	}
	latest, valid := parseAutoDJAddition(history[len(history)-1])
	if !valid || latest.EntryID != id(21004) || latest.Method != "metadata" ||
		len(autoDJExcludedRecordings(config, 0)) != 0 || len(autoDJExcludedRecordings(config, 1001)) != autoDJRepeatExclusionLimit ||
		autoDJExcludedRecordings(config, 1)[0] != id(31004) || autoDJExcludedRecordings(config, 1000)[0] != id(30005) {
		t.Fatal("recent bounds or committed provenance are wrong")
	}
	body := map[string]any{"expected_version": row["version"], "enabled": true, "recipe_id": id(5),
		"target": int64(20), "low_water": int64(5), "sonic_seed_mode": "fixed"}
	recipe := &playbackAutoDJRecipe{ID: id(5), Owner: "synthetic-owner", Name: "Synthetic recipe", Version: 1,
		Config: map[string]any{"sources": []any{map[string]any{"kind": "library", "name": "Library", "weight": json.Number("100")}}}}
	next, _, err := playbackAutoDJConfigureState(row, body, recipe, recipe.Owner, "synthetic-digest", now)
	if err != nil {
		t.Fatal(err)
	}
	reconfigured := next["auto_dj"].(map[string]any)
	for _, key := range []string{"addition_history", "recent_addition_recordings"} {
		if !playbackJSONEqual(config[key], reconfigured[key]) {
			t.Fatal("reconfiguring must preserve committed history")
		}
	}
}
