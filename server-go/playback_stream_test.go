package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

//go:embed playback_stream_fixture.json
var playbackStreamFixture []byte

type playbackStreamGolden struct {
	Secret, Digest, Now string
	Cases               []struct {
		Name, Digest, Secret, Now, Detail    string
		Row, Payload, Claims, Target, Result map[string]any
		Duration                             any
		PreviousDuration                     any `json:"previous_duration"`
		Exists                               bool
		Profile                              any
		Status                               int
		Events                               []map[string]any
		ReceiptHash                          *string `json:"receipt_hash"`
	}
	Prepare []struct {
		Row, Target, Claims, Next map[string]any
		MediaClaims               map[string]any `json:"media_claims"`
	}
}

func playbackStreamGoldens(t *testing.T) playbackStreamGolden {
	t.Helper()
	var values playbackStreamGolden
	if err := tracksDecode(playbackStreamFixture, &values); err != nil {
		t.Fatal(err)
	}
	return values
}
func playbackStreamEquivalent(left, right any) bool {
	a, ae := json.Marshal(left)
	b, be := json.Marshal(right)
	if ae != nil || be != nil {
		return false
	}
	var x, y any
	if tracksDecode(a, &x) != nil || tracksDecode(b, &y) != nil {
		return false
	}
	return playbackPreparedEquivalent(x, y)
}

func TestPlaybackStreamPythonContracts(t *testing.T) {
	fixture := playbackStreamGoldens(t)
	for _, item := range fixture.Cases {
		t.Run(item.Name, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339Nano, item.Now)
			if err != nil {
				t.Fatal(err)
			}
			before, _ := json.Marshal(item.Row)
			body, err := parsePlaybackOutputInput("transition", mustStreamJSON(t, item.Payload))
			if err != nil {
				t.Fatal(err)
			}
			var state map[string]any
			var listened float64
			var event bool
			err = playbackVerifyLease(item.Row, body, now)
			if err == nil {
				var claims, target map[string]any
				claims, err = playbackPreparedVerify([]byte(item.Secret), body["prepared_token"].(string))
				if err == nil {
					target, err = playbackPreparedPlan(item.Row, []byte(item.Secret))
				}
				if err == nil {
					err = playbackTransitionPreflight(item.Row, body, claims, target, item.Digest, now)
				}
				if err == nil {
					err = playbackTransitionSource(claims, map[string]any{"profile": item.Profile}, strings.Repeat("f", 64))
				}
				if err == nil {
					state, listened, event, err = playbackTransitionState(item.Row, body, target, item.Duration, item.PreviousDuration, item.Exists, now)
				}
			}
			if item.Status != 0 {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != item.Status || failure.Message != item.Detail {
					t.Fatalf("Python error mismatch: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if !playbackStreamEquivalent(state, item.Result["session"]) {
					t.Fatal("Python transition state mismatch")
				}
				if event != (len(item.Events) > 0) {
					t.Fatal("listening event threshold mismatch")
				}
				if event && !playbackPreparedEqual(listened, item.Events[0]["listened_seconds"]) {
					t.Fatal("listened_seconds mismatch")
				}
				digest, err := playbackIdentityHash("natural_transition", body)
				if err != nil || item.ReceiptHash == nil || digest != *item.ReceiptHash {
					t.Fatal("actual Python receipt hash mismatch")
				}
			}
			after, _ := json.Marshal(item.Row)
			if !bytes.Equal(before, after) {
				t.Fatal("input state mutated")
			}
		})
	}
	if len(fixture.Cases) != 60 {
		t.Fatal("missing transition golden cases")
	}
}
func mustStreamJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func TestPlaybackStreamPreparedTickets(t *testing.T) {
	fixture := playbackStreamGoldens(t)
	now, err := time.Parse(time.RFC3339Nano, fixture.Now)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{mediaSecret: []byte(fixture.Secret)}
	for _, item := range fixture.Prepare {
		target, err := playbackPreparedPlan(item.Row, s.mediaSecret)
		if err != nil || !playbackStreamEquivalent(target, item.Target) {
			t.Fatal("prepare target mismatch")
		}
		entry := target["entry"].(map[string]any)
		asset := playbackStreamAsset{Asset: playbackAsset{ID: entry["asset_id"].(string), Metadata: map[string]any{"title": "合成🎵", "duration": 120}}, Hash: strings.Repeat("f", 64)}
		result, err := s.playbackPreparedResponse(item.Row, target, asset, fixture.Digest, now)
		if err != nil {
			t.Fatal(err)
		}
		next := result["next"].(map[string]any)
		claims, err := playbackPreparedVerify(s.mediaSecret, next["token"].(string))
		if err != nil || !playbackStreamEquivalent(claims, item.Claims) {
			t.Fatal("prepared claims mismatch")
		}
		_, ticket, _ := strings.Cut(next["url"].(string), "?ticket=")
		mediaClaims, err := s.decodeMediaTicket(ticket, asset.Asset.ID, float64(now.Unix()))
		if err != nil || !playbackStreamEquivalent(mediaClaims, item.MediaClaims) {
			t.Fatal("prepared media claims mismatch")
		}
		delete(next, "token")
		delete(next, "url")
		if !playbackStreamEquivalent(next, item.Next) {
			t.Fatal("prepared response mismatch")
		}
	}
}
func TestPlaybackStreamKeepsConversionFence(t *testing.T) {
	q := &playbackQualityRuntime{}
	row := playbackNewRow("synthetic-session", "owner", "name", "current", time.Now())
	now := time.Now()
	q.remember("synthetic-session", 0, "old", map[string]any{"profile_id": "profile"}, map[string]any{"profile": map[string]any{"codec": "mp3"}}, now)
	if q.runtime("synthetic-session", 0, "current", now)["stream"] != nil {
		t.Fatal("old stream exposed in public view")
	}
	raw := playbackStreamRuntime(q, row, now)
	stream, _ := raw["stream"].(map[string]any)
	if !tracksTruth(stream["profile"]) {
		t.Fatal("prepare lost active conversion fence")
	}
	stream["profile"] = nil
	if !tracksTruth(playbackStreamRuntime(q, row, now)["stream"].(map[string]any)["profile"]) {
		t.Fatal("runtime leaked mutable stream")
	}
	if len(playbackStreamRuntime(q, row, now.Add(120*time.Second))) != 0 {
		t.Fatal("runtime did not expire")
	}
}
