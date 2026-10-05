//go:build linux

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// Uses only the fixture's synthetic asset/token and a synthetic library/file.
// No production-library row or music file is modified, even in the clone.
func testPlaybackStreamStorage(t *testing.T, s *server, ctx context.Context, authorization, sessionID, assetID, tokenID string, read func() map[string]any, identity func() string) {
	t.Helper()
	code := func(err error, want int) {
		t.Helper()
		var failure *coreHTTPError
		if !errors.As(err, &failure) || failure.Status != want {
			t.Fatalf("stream expected %d: %T", want, err)
		}
	}
	parse := func(kind string, body map[string]any) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(body)
		value, err := parsePlaybackOutputInput(kind, raw)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	directory := t.TempDir()
	path := filepath.Join(directory, "synthetic.flac")
	content := []byte("synthetic-original-file-not-audio")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(directory)
	if err != nil {
		t.Fatal(err)
	}
	stat := info.Sys().(*syscall.Stat_t)
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	rootIdentity, err := originalRootIdentity(directory, string(mounts), uint64(stat.Dev), stat.Ino)
	if err != nil {
		t.Fatal(err)
	}
	var originalLibrary, originalRelative, originalSize, originalMtime, originalHash string
	if err = s.pool.QueryRow(ctx, `SELECT library_id,relative_path,size,mtime_ns,COALESCE(content_hash,'') FROM file_assets WHERE id=$1`, assetID).Scan(&originalLibrary, &originalRelative, &originalSize, &originalMtime, &originalHash); err != nil {
		t.Fatal(err)
	}
	var raw, oldGrants []byte
	if err = s.pool.QueryRow(ctx, `SELECT row_to_json(l) FROM libraries l WHERE id=$1`, originalLibrary).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if err = s.pool.QueryRow(ctx, `SELECT library_ids FROM api_tokens WHERE id=$1`, tokenID).Scan(&oldGrants); err != nil {
		t.Fatal(err)
	}
	var library map[string]any
	if err = tracksDecode(raw, &library); err != nil {
		t.Fatal(err)
	}
	libraryID := identity()
	library["id"], library["root"], library["root_identity"] = libraryID, directory, rootIdentity
	raw, _ = json.Marshal(library)
	if _, err = s.pool.Exec(ctx, `INSERT INTO libraries SELECT (json_populate_record(NULL::libraries,$1::json)).*`, json.RawMessage(raw)); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, e1 := s.pool.Exec(cleanup, `UPDATE file_assets SET library_id=$2,relative_path=$3,size=$4,mtime_ns=$5,content_hash=$6 WHERE id=$1`, assetID, originalLibrary, originalRelative, originalSize, originalMtime, originalHash)
		_, e2 := s.pool.Exec(cleanup, `UPDATE api_tokens SET library_ids=$2 WHERE id=$1`, tokenID, json.RawMessage(oldGrants))
		_, e3 := s.pool.Exec(cleanup, `DELETE FROM libraries WHERE id=$1`, libraryID)
		if e1 != nil || e2 != nil || e3 != nil {
			t.Error("synthetic stream fixture cleanup failed")
		}
	}()
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(content)
	revision := hex.EncodeToString(hash[:])
	if _, err = s.pool.Exec(ctx, `UPDATE file_assets SET library_id=$2,relative_path='synthetic.flac',size=$3,mtime_ns=$4,content_hash=$5 WHERE id=$1`, assetID, libraryID, strconv.Itoa(len(content)), strconv.FormatInt(info.ModTime().UnixNano(), 10), revision); err != nil {
		t.Fatal(err)
	}
	grants, _ := json.Marshal([]string{originalLibrary, libraryID})
	if _, err = s.pool.Exec(ctx, `UPDATE api_tokens SET library_ids=$2 WHERE id=$1`, tokenID, json.RawMessage(grants)); err != nil {
		t.Fatal(err)
	}
	row := read()
	raw, _ = json.Marshal(map[string]any{"action": "replace", "command_id": identity(), "expected_version": row["version"], "source": map[string]any{"asset_ids": []string{assetID, assetID}}, "play_when_ready": true})
	command, err := parsePlaybackCommand(raw)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := s.executePlaybackCommand(ctx, authorization, sessionID, command, resolvePlaybackQueueSource)
	if err != nil {
		t.Fatal(err)
	}
	claim := parse("claim", map[string]any{"command_id": identity(), "expected_version": installed.Row["version"], "client_id": identity(), "label": "Synthetic stream output", "takeover": true})
	claimed, err := s.executePlaybackClaim(ctx, authorization, sessionID, claim)
	if err != nil {
		t.Fatal(err)
	}
	row = claimed.Playback.Row
	if _, err = s.pool.Exec(ctx, `UPDATE playback_sessions SET lease_until=$2,reported_entry_id=current_entry_id,reported_revision=transport_revision,reported_state='playing',reported_position=119,reported_at=$3,listened_seconds=59,report_sequence=4 WHERE id=$1`, sessionID, float64(time.Now().Unix())+100, float64(time.Now().UnixMicro())/1e6-2); err != nil {
		t.Fatal(err)
	}
	row = read()
	runtime := &playbackQualityRuntime{}
	prepare := parse("prepare", map[string]any{"generation": row["output_generation"], "lease_token": claimed.LeaseToken, "expected_version": row["version"]})
	prepared, err := s.preparePlaybackNext(ctx, authorization, sessionID, prepare, runtime)
	if err != nil {
		t.Fatalf("native prepare: %T", err)
	}
	next, ok := prepared["next"].(map[string]any)
	if !ok {
		t.Fatal("missing prepared original")
	}
	body := parse("transition", map[string]any{"generation": row["output_generation"], "lease_token": claimed.LeaseToken, "command_id": next["command_id"], "expected_version": row["version"], "prepared_token": next["token"], "sequence": 5, "previous_position": 120, "position": .5})
	before := read()
	transitioned, err := s.executePlaybackTransition(ctx, authorization, sessionID, body, runtime)
	if err != nil {
		t.Fatalf("native transition: %T", err)
	}
	if transitioned.Playback.Row["playback_id"] != next["playback_id"] || transitioned.Playback.Row["current_entry_id"] != next["entry_id"] || transitioned.Playback.Row["reported_state"] != "loading" || playbackInteger(transitioned.Playback.Row["version"]) != playbackInteger(before["version"])+1 || playbackInteger(transitioned.Playback.Row["queue_version"]) != playbackInteger(before["queue_version"]) {
		t.Fatal("native transition state/revisions mismatch")
	}
	var eventCount int
	var listened float64
	if err = s.pool.QueryRow(ctx, `SELECT count(*),COALESCE(max(listened_seconds),0) FROM listen_events WHERE event_id=$1`, before["playback_id"]).Scan(&eventCount, &listened); err != nil || eventCount != 1 || listened != 60 {
		t.Fatal("native transition listening event mismatch")
	}
	replayed, err := s.executePlaybackTransition(ctx, authorization, sessionID, body, runtime)
	if err != nil || !replayed.Playback.Duplicate || !playbackJSONEqual(replayed.Playback.Row, transitioned.Playback.Row) {
		t.Fatal("native transition replay changed state")
	}
	changed := playbackClone(body).(map[string]any)
	changed["position"] = json.Number("1.0")
	_, err = s.executePlaybackTransition(ctx, authorization, sessionID, changed, runtime)
	code(err, 409)
	changed = playbackClone(body).(map[string]any)
	changed["generation"] = json.Number("18446744073709551617")
	_, err = s.executePlaybackTransition(ctx, authorization, sessionID, changed, runtime)
	code(err, 409)
	// Repeat-one keeps a future prepared occurrence while retaining the queue.
	if _, err = s.pool.Exec(ctx, `UPDATE playback_sessions SET repeat_mode='one' WHERE id=$1`, sessionID); err != nil {
		t.Fatal(err)
	}
	row = read()
	prepare["expected_version"] = row["version"]
	prepared, err = s.preparePlaybackNext(ctx, authorization, sessionID, prepare, runtime)
	if err != nil {
		t.Fatal(err)
	}
	next = prepared["next"].(map[string]any)
	body = parse("transition", map[string]any{"generation": row["output_generation"], "lease_token": claimed.LeaseToken, "command_id": next["command_id"], "expected_version": row["version"], "prepared_token": next["token"], "sequence": 6, "previous_position": 120, "position": .5})
	before = read()
	if err = os.WriteFile(path, append(content, 'x'), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = s.executePlaybackTransition(ctx, authorization, sessionID, body, runtime)
	code(err, 409)
	if !playbackJSONEqual(before, read()) {
		t.Fatal("changed original transitioned or extended lease")
	}
	// A duplicate receipt after UPDATE rolls back the new state and listen insert.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	state := playbackClone(before).(map[string]any)
	state["version"] = playbackInteger(before["version"]) + 1
	state["desired_position"] = 3
	digest, _ := playbackIdentityHash("natural_transition", body)
	_, err = playbackCommitTransition(ctx, tx, before, state, replayed.Playback.Receipt, digest, playbackListenFacts{}, 0, false, time.Now())
	if err == nil {
		_ = tx.Rollback(ctx)
		t.Fatal("duplicate transition receipt did not reject")
	}
	_ = tx.Rollback(ctx)
	if !playbackJSONEqual(before, read()) {
		t.Fatal("transition receipt failure did not roll back state")
	}
	t.Log("PostgreSQL stream: native prepare/transition, original size/mtime fence, repeat-one preparation, exact replay, large generation rejection, listening event and receipt rollback verified")
	testPlaybackHTTPStorage(t, s, ctx, authorization, sessionID, assetID, tokenID, path, read, identity)
}
