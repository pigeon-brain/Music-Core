package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

// Called only by the guarded disposable PostgreSQL test. Uses synthetic rows
// and the same service methods that the full output owner will route.
func testPlaybackOutputStorage(t *testing.T, s *server, ctx context.Context, authorization, sessionID, assetID, owner string, read func() map[string]any, identity func() string) {
	t.Helper()
	code := func(err error, want int) {
		t.Helper()
		var failure *coreHTTPError
		if !errors.As(err, &failure) || failure.Status != want {
			t.Fatalf("output expected %d; got %T", want, err)
		}
	}
	parse := func(kind string, values map[string]any) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(values)
		body, err := parsePlaybackOutputInput(kind, raw)
		if err != nil {
			t.Fatal("output fixture parse failed")
		}
		return body
	}
	row := read()
	raw, _ := json.Marshal(map[string]any{"action": "replace", "command_id": identity(), "expected_version": row["version"], "source": map[string]any{"asset_ids": []string{assetID, assetID}}, "play_when_ready": true})
	command, err := parsePlaybackCommand(raw)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := s.executePlaybackCommand(ctx, authorization, sessionID, command, resolvePlaybackQueueSource)
	if err != nil {
		t.Fatalf("output queue install: %T", err)
	}
	claim := parse("claim", map[string]any{"command_id": identity(), "expected_version": installed.Row["version"], "client_id": identity(), "label": " Synthetic output "})
	claimed, err := s.executePlaybackClaim(ctx, authorization, sessionID, claim)
	if err != nil || claimed.LeaseToken == nil || claimed.LeaseSeconds <= 0 {
		t.Fatalf("output claim: %T", err)
	}
	row = claimed.Playback.Row
	if playbackInteger(row["version"]) != playbackInteger(installed.Row["version"])+1 || playbackInteger(row["seek_revision"]) != playbackInteger(installed.Row["seek_revision"])+1 || row["output_label"] != "Synthetic output" {
		t.Fatal("claim revision/label contract")
	}
	duplicate, err := s.executePlaybackClaim(ctx, authorization, sessionID, claim)
	if err != nil || !duplicate.Playback.Duplicate || duplicate.LeaseToken != claimed.LeaseToken || !playbackJSONEqual(row, duplicate.Playback.Row) {
		t.Fatal("claim exact replay changed output")
	}
	different := playbackClone(claim).(map[string]any)
	different["label"] = "Different"
	_, err = s.executePlaybackClaim(ctx, authorization, sessionID, different)
	code(err, 409)
	takeover := playbackClone(claim).(map[string]any)
	takeover["command_id"], takeover["client_id"], takeover["expected_version"] = identity(), identity(), row["version"]
	_, err = s.executePlaybackClaim(ctx, authorization, sessionID, takeover)
	code(err, 409)
	stale := playbackClone(takeover).(map[string]any)
	stale["expected_version"], stale["takeover"] = json.Number("18446744073709551617"), true
	_, err = s.executePlaybackClaim(ctx, authorization, sessionID, stale)
	code(err, 409)
	// A saved claim does not revive a dead lease or issue its token again.
	if _, err = s.pool.Exec(ctx, `UPDATE playback_sessions SET lease_until=$2 WHERE id=$1`, sessionID, float64(time.Now().Unix())-1); err != nil {
		t.Fatal(err)
	}
	expired, err := s.executePlaybackClaim(ctx, authorization, sessionID, claim)
	if err != nil || !expired.Playback.Duplicate || expired.LeaseToken != nil || expired.LeaseSeconds != 0 {
		t.Fatal("expired claim replay revived output")
	}
	if _, err = s.pool.Exec(ctx, `UPDATE playback_sessions SET lease_until=$2 WHERE id=$1`, sessionID, float64(time.Now().Unix())+120); err != nil {
		t.Fatal(err)
	}
	row = read()
	version := playbackInteger(row["version"])
	report := parse("report", map[string]any{"generation": row["output_generation"], "lease_token": claimed.LeaseToken, "sequence": 1, "transport_revision": row["transport_revision"], "entry_id": row["current_entry_id"], "state": "playing", "position": 0})
	reported, err := s.executePlaybackReport(ctx, authorization, sessionID, report)
	if err != nil || !reported.Accepted || playbackInteger(reported.Playback.Row["version"]) != version {
		t.Fatalf("ordinary report changed command version: %T", err)
	}
	before := read()
	old := playbackClone(report).(map[string]any)
	old["transport_revision"], old["entry_id"] = json.Number("999"), nil
	repeated, err := s.executePlaybackReport(ctx, authorization, sessionID, old)
	if err != nil || repeated.Accepted || !playbackJSONEqual(before, read()) {
		t.Fatal("repeated report extended lease or changed state")
	}
	bad := playbackClone(report).(map[string]any)
	bad["sequence"], bad["position"] = json.Number("2"), json.Number("121.1")
	_, err = s.executePlaybackReport(ctx, authorization, sessionID, bad)
	code(err, 400)
	if !playbackJSONEqual(before, read()) {
		t.Fatal("invalid duration wrote state")
	}
	bad["generation"] = json.Number("18446744073709551617")
	_, err = s.executePlaybackReport(ctx, authorization, sessionID, bad)
	code(err, 409)
	// Real wall time and position, not a large seek jump, crosses the threshold.
	if _, err = s.pool.Exec(ctx, `UPDATE playback_sessions SET reported_at=$2,reported_position=0,listened_seconds=0 WHERE id=$1`, sessionID, float64(time.Now().Unix())-60); err != nil {
		t.Fatal(err)
	}
	report["sequence"], report["position"] = json.Number("2"), json.Number("60.0")
	listened, err := s.executePlaybackReport(ctx, authorization, sessionID, report)
	if err != nil || !listened.Accepted {
		t.Fatalf("listening report: %T", err)
	}
	var count int
	var seconds float64
	if err = s.pool.QueryRow(ctx, `SELECT count(*),max(listened_seconds) FROM listen_events WHERE user_id=$1 AND session_id=$2`, owner, sessionID).Scan(&count, &seconds); err != nil || count != 1 || seconds < 60 {
		t.Fatal("listening event not recorded")
	}
	report["sequence"], report["position"] = json.Number("3"), json.Number("61.0")
	if _, err = s.executePlaybackReport(ctx, authorization, sessionID, report); err != nil {
		t.Fatal("following report failed")
	}
	var following float64
	if err = s.pool.QueryRow(ctx, `SELECT listened_seconds FROM listen_events WHERE event_id=$1`, before["playback_id"]).Scan(&following); err != nil || following != seconds {
		t.Fatal("existing event rewritten")
	}
	// All contenders share the same sequence: exactly one accepted write.
	report["sequence"] = json.Number("4")
	var mutex sync.Mutex
	var wait sync.WaitGroup
	start := make(chan struct{})
	accepted, rejected, failed := 0, 0, 0
	for i := 0; i < 20; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			got, err := s.executePlaybackReport(ctx, authorization, sessionID, report)
			mutex.Lock()
			defer mutex.Unlock()
			if err != nil {
				failed++
			} else if got.Accepted {
				accepted++
			} else {
				rejected++
			}
		}()
	}
	close(start)
	wait.Wait()
	if accepted != 1 || rejected != 19 || failed != 0 || playbackInteger(read()["version"]) != version {
		t.Fatalf("report concurrency accepted=%d repeated=%d failure=%d", accepted, rejected, failed)
	}
	// Event insertion failure rolls back the already guarded session update.
	before = read()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		t.Fatal(err)
	}
	locked, err := playbackOwned(ctx, tx, actor, false, sessionID, true)
	if err != nil {
		t.Fatal(err)
	}
	state := playbackClone(locked).(map[string]any)
	state["report_sequence"], state["reported_position"] = int64(5), float64(62)
	if err = playbackWriteState(ctx, tx, locked, state, true); err != nil {
		t.Fatal(err)
	}
	err = insertPlaybackListenEvent(ctx, tx, locked, identity(), 62) // duplicate PK / invalid recording, either must roll back.
	if err == nil {
		t.Fatal("forced listen insert unexpectedly succeeded")
	}
	_ = tx.Rollback(ctx)
	if !playbackJSONEqual(before, read()) {
		t.Fatal("listen failure left a session update")
	}
	// The extra output guard detects generation changes even at same version.
	tx, err = s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `UPDATE playback_sessions SET output_generation=output_generation+1 WHERE id=$1`, sessionID); err != nil {
		t.Fatal(err)
	}
	state = playbackClone(before).(map[string]any)
	state["report_sequence"] = int64(5)
	err = playbackWriteState(ctx, tx, before, state, true)
	code(err, 409)
	_ = tx.Rollback(ctx)
	if !playbackJSONEqual(before, read()) {
		t.Fatal("generation guard rollback failed")
	}
	report["sequence"], report["position"], report["state"] = json.Number("5"), json.Number("118.9"), "ended"
	_, err = s.executePlaybackReport(ctx, authorization, sessionID, report)
	code(err, 400)
	report["position"] = json.Number("120")
	ended, err := s.executePlaybackReport(ctx, authorization, sessionID, report)
	if err != nil || !ended.Accepted || ended.Playback.Row["playback_id"] == before["playback_id"] || playbackInteger(ended.Playback.Row["version"]) != version+1 || ended.Playback.Row["queue_version"] != before["queue_version"] {
		t.Fatalf("ended advance contract: %T", err)
	}
	// Recovery preserves identity/queue and observed position, but invalidates
	// the lease before any output can resume after a service restart.
	before = read()
	if _, err = s.recoverPlaybackOutputs(ctx); err != nil {
		t.Fatalf("output recovery: %T", err)
	}
	row = read()
	if row["output_id"] != before["output_id"] || row["output_label"] != before["output_label"] || row["lease_digest"] != nil || row["lease_until"] != nil || row["reported_state"] != "interrupted" || row["desired_state"] != "paused" || playbackInteger(row["output_generation"]) != playbackInteger(before["output_generation"])+1 || !playbackJSONEqual(row["queue"], before["queue"]) {
		t.Fatal("recovery contract")
	}
	_, err = s.executePlaybackReport(ctx, authorization, sessionID, report)
	code(err, 409)
	t.Log("PostgreSQL outputs: claim replay/takeover/expiry, report duration/lease/order, 20 concurrent reports, listen atomic rollback, generation fence, ended and recovery verified")
}
