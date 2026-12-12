package main

import (
	"testing"
	"time"
)

func TestPlaybackOutputSelectionFences(t *testing.T) {
	now := time.Unix(1700000000, 0)
	registry := &playbackOutputRegistry{}
	registry.clean(now)
	row := map[string]any{"id": "session", "desired_state": "paused"}
	auto := map[string]any{"client_id": "pc", "paused_only": true}
	if err := registry.claimAllowed(row, auto, now); err != nil {
		t.Fatal(err)
	}
	row["desired_state"] = "playing"
	if err := registry.claimAllowed(row, auto, now); err == nil {
		t.Fatal("startup could claim playing session")
	}
	row["desired_state"] = "paused"
	registry.devices[playbackOutputKey{"session", "phone"}] = playbackPresence{ID: "phone", expires: now.Add(playbackPresenceTTL)}
	registry.selections["session"] = playbackSelection{"phone", "selected", now.Add(playbackPresenceTTL)}
	if err := registry.claimAllowed(row, auto, now); err == nil {
		t.Fatal("startup could claim a pending handoff")
	}
	claim := map[string]any{"client_id": "phone", "selection_id": "selected"}
	if err := registry.claimAllowed(row, claim, now); err != nil {
		t.Fatal(err)
	}
	claim["client_id"] = "pc"
	if err := registry.claimAllowed(row, claim, now); err == nil {
		t.Fatal("other device used the offer")
	}
	claim["client_id"] = "phone"
	if err := registry.claimAllowed(row, claim, now.Add(playbackPresenceTTL)); err == nil {
		t.Fatal("expired offer accepted")
	}
	snapshot := registry.snapshot("session", "")
	if len(snapshot["outputs"].([]playbackPresence)) != 0 || snapshot["pendingDeviceId"] != nil {
		t.Fatal("expired devices still advertised")
	}
}
