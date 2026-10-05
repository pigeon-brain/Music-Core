package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPlaybackStoragePostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_PLAYBACK_TEST_DSN")
	if dsn == "" {
		t.Skip("disposable PostgreSQL playback fixture requires MUSIC_GO_PLAYBACK_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("playback fixtures require a musiccore_go_probe_ disposable database")
	}
	cfg.MaxConns = 8
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	identity := func() string {
		id, err := documentID()
		if err != nil {
			t.Fatal("fixture identity failed")
		}
		return id
	}
	owner, sessionID, tokenID := "synthetic-go-playback-"+identity(), identity(), identity()
	token := "synthetic-go-playback-token-" + identity()
	digest := sha256.Sum256([]byte(token))
	var template []byte
	if err = pool.QueryRow(ctx, `SELECT row_to_json(f) FROM file_assets f JOIN libraries l ON l.id=f.library_id WHERE f.status='available' AND l.status NOT IN ('unavailable','not_scanned') LIMIT 1`).Scan(&template); err != nil {
		t.Fatal("disposable fixture requires an available indexed asset")
	}
	var asset map[string]any
	if err = tracksDecode(template, &asset); err != nil {
		t.Fatal("fixture template decode failed")
	}
	assetID, missingID := identity(), identity()
	asset["id"], asset["relative_path"], asset["catalog_duplicate"] = assetID, "synthetic-go-playback/no-audio.flac", true
	asset["tags"] = map[string]any{"title": "Synthetic", "duration": 120, "codec": "FLAC"}
	raw, _ := json.Marshal(asset)
	library, _ := asset["library_id"].(string)
	grants, _ := json.Marshal([]string{library})
	if _, err = pool.Exec(ctx, `INSERT INTO file_assets SELECT (json_populate_record(NULL::file_assets,$1::json)).*`, json.RawMessage(raw)); err != nil {
		t.Fatal("fixture asset insertion failed")
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = pool.Exec(cleanup, `DELETE FROM playback_sessions WHERE owner_id=$1`, owner)
		_, _ = pool.Exec(cleanup, `DELETE FROM listen_events WHERE user_id=$1`, owner)
		_, _ = pool.Exec(cleanup, `DELETE FROM api_tokens WHERE id=$1`, tokenID)
		_, _ = pool.Exec(cleanup, `DELETE FROM stream_preferences WHERE owner_id=$1`, owner)
		_, _ = pool.Exec(cleanup, `DELETE FROM file_assets WHERE id=$1`, assetID)
	}()
	if _, err = pool.Exec(ctx, `INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked) VALUES($1,$2,$3,$4,false)`, tokenID, owner, hex.EncodeToString(digest[:]), json.RawMessage(grants)); err != nil {
		t.Fatal("fixture token insertion failed")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	row := playbackNewRow(sessionID, owner, "Synthetic queue 계약", identity(), time.Now())
	if err = playbackInsertSession(ctx, tx, row); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal("fixture session insertion failed")
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	upstream, _ := url.Parse("http://127.0.0.1:1") // No fallback process is started or called.
	s := newServer(pool, "synthetic-configured-admin", upstream)
	resolver := func(_ context.Context, _ pgx.Tx, _ principal, _ bool, source map[string]any, now time.Time) ([]string, map[string]any, error) {
		items, _ := source["asset_ids"].([]any)
		ids := make([]string, len(items))
		for i, item := range items {
			ids[i], _ = item.(string)
		}
		return ids, map[string]any{"kind": "selection", "evaluated_at": playbackStamp(now)}, nil
	}
	command := func(action string, version int64, fields map[string]any) (playbackCommand, string) {
		payload := map[string]any{"command_id": identity(), "expected_version": version, "action": action}
		for key, value := range fields {
			payload[key] = value
		}
		raw, _ := json.Marshal(payload)
		cmd, err := parsePlaybackCommand(raw)
		if err != nil {
			t.Fatal("fixture command normalization failed")
		}
		digest, err := playbackCommandHash(cmd)
		if err != nil {
			t.Fatal(err)
		}
		return cmd, digest
	}
	execute := func(cmd playbackCommand, hash string) (playbackMutation, error) {
		actualHash, err := playbackCommandHash(cmd)
		if err != nil || actualHash != hash {
			t.Fatal("fixture receipt identity differs")
		}
		return s.executePlaybackCommand(ctx, "Bearer "+token, sessionID, cmd, resolver)
	}
	assertCode := func(err error, code int) {
		t.Helper()
		var failure *coreHTTPError
		if !errors.As(err, &failure) || failure.Status != code {
			t.Fatalf("expected status %d; received %T", code, err)
		}
	}
	read := func() map[string]any {
		t.Helper()
		var raw []byte
		if err := pool.QueryRow(ctx, `SELECT row_to_json(p) FROM playback_sessions p WHERE id=$1`, sessionID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		row, err := playbackDecodeRow(raw)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}

	// Duplicate physical files remain separate occurrences, with full source data.
	cmd, hash := command("replace", 1, map[string]any{"source": map[string]any{"asset_ids": []string{assetID, assetID}}, "play_when_ready": false})
	first, err := execute(cmd, hash)
	if err != nil {
		t.Fatalf("initial command failed: %T", err)
	}
	queue, _ := playbackQueue(first.Row["queue"])
	if len(queue) != 2 || queue[0]["id"] == queue[1]["id"] || first.Row["desired_state"] != "paused" || playbackInteger(first.Row["queue_version"]) != 2 {
		t.Fatal("occurrence/revision contract failed")
	}
	second, err := execute(cmd, hash)
	if err != nil || !second.Duplicate || playbackInteger(second.Receipt["applied_version"]) != 2 {
		t.Fatal("exact replay failed")
	}
	changed := cmd
	changed.Payload = playbackClone(cmd.Payload).(map[string]any)
	changed.Payload["play_when_ready"] = true
	changedHash, _ := playbackCommandHash(changed)
	_, err = execute(changed, changedHash)
	assertCode(err, 409)
	cmd2, hash2 := command("pause", 2, nil)
	third, err := execute(cmd2, hash2)
	if err != nil || playbackInteger(third.Row["version"]) != 3 || playbackInteger(third.Row["queue_version"]) != 2 {
		t.Fatal("transport command revised queue")
	}
	replay, err := execute(cmd, hash)
	if err != nil || !replay.Duplicate || playbackInteger(replay.Row["version"]) != 3 || playbackInteger(replay.Receipt["applied_version"]) != 2 {
		t.Fatal("replay did not return live version and original receipt")
	}
	stale, staleHash := command("clear", 1, nil)
	_, err = execute(stale, staleHash)
	assertCode(err, 409)

	// Error checks cannot change the row or append any command receipt.
	before := read()
	bad, badHash := command("seek", 3, map[string]any{"position": 121})
	_, err = execute(bad, badHash)
	assertCode(err, 400)
	bad, badHash = command("append", 3, map[string]any{"source": map[string]any{"asset_ids": []string{missingID}}})
	_, err = execute(bad, badHash)
	assertCode(err, 403)
	if !playbackJSONEqual(before, read()) {
		t.Fatal("failed preflight mutated stored state")
	}
	if _, err = pool.Exec(ctx, `UPDATE file_assets SET status='missing' WHERE id=$1`, assetID); err != nil {
		t.Fatal(err)
	}
	bad, badHash = command("play", 3, nil)
	_, err = execute(bad, badHash)
	assertCode(err, 409)
	if _, err = pool.Exec(ctx, `UPDATE file_assets SET status='available' WHERE id=$1`, assetID); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE api_tokens SET library_ids='[]'::json WHERE id=$1`, tokenID); err != nil {
		t.Fatal(err)
	}
	_, err = execute(cmd, hash)
	assertCode(err, 403) // replay still authorizes the full queue.
	if _, err = pool.Exec(ctx, `UPDATE api_tokens SET library_ids=$2 WHERE id=$1`, tokenID, json.RawMessage(grants)); err != nil {
		t.Fatal(err)
	}
	other, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = playbackOwned(ctx, other, principal{User: "synthetic-foreign-owner"}, true, sessionID, false)
	assertCode(err, 404)
	_ = other.Rollback(ctx)

	// A constraint failure after UPDATE must roll back BOTH state and receipt.
	before = read()
	failed, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	newState := playbackClone(before).(map[string]any)
	newState["desired_state"] = "stopped"
	_, err = playbackCommitCommand(ctx, failed, before, newState, cmd.CommandID, hash, "stop", time.Now())
	if err == nil {
		_ = failed.Rollback(ctx)
		t.Fatal("duplicate receipt did not fail after update")
	}
	_ = failed.Rollback(ctx)
	if !playbackJSONEqual(before, read()) {
		t.Fatal("receipt failure did not roll back updated row")
	}

	// Guarded UPDATE cannot silently overwrite a writer that changed catalog/version.
	guard, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE playback_sessions SET version=version+1 WHERE id=$1`, sessionID); err != nil {
		_ = guard.Rollback(ctx)
		t.Fatal(err)
	}
	_, err = playbackCommitCommand(ctx, guard, before, playbackClone(before).(map[string]any), identity(), strings.Repeat("a", 64), "pause", time.Now())
	assertCode(err, 409)
	_ = guard.Rollback(ctx)

	concurrent := func(sameIdentity bool) {
		t.Helper()
		version := playbackInteger(read()["version"])
		common, commonHash := command("append", version, map[string]any{"source": map[string]any{"asset_ids": []string{assetID}}})
		var wait sync.WaitGroup
		var mutex sync.Mutex
		successes, duplicates, conflicts, unexpected := 0, 0, 0, 0
		start := make(chan struct{})
		for i := 0; i < 20; i++ {
			local, localHash := common, commonHash
			if !sameIdentity {
				local, localHash = command("append", version, map[string]any{"source": map[string]any{"asset_ids": []string{assetID}}})
			}
			wait.Add(1)
			go func(cmd playbackCommand, hash string) {
				defer wait.Done()
				<-start
				got, err := execute(cmd, hash)
				mutex.Lock()
				defer mutex.Unlock()
				if err == nil {
					if got.Duplicate {
						duplicates++
					} else {
						successes++
					}
					if playbackInteger(got.Receipt["applied_version"]) != version+1 {
						unexpected++
					}
				} else {
					var failure *coreHTTPError
					if errors.As(err, &failure) && failure.Status == 409 {
						conflicts++
					} else {
						unexpected++
					}
				}
			}(local, localHash)
		}
		close(start)
		wait.Wait()
		if successes != 1 || unexpected != 0 || sameIdentity && duplicates != 19 || !sameIdentity && conflicts != 19 {
			t.Fatalf("concurrency result new=%d duplicate=%d conflict=%d unexpected=%d", successes, duplicates, conflicts, unexpected)
		}
		if playbackInteger(read()["version"]) != version+1 {
			t.Fatal("concurrent commands applied more than once")
		}
	}
	concurrent(true)
	concurrent(false)
	testPlaybackOutputStorage(t, s, ctx, "Bearer "+token, sessionID, assetID, owner, read, identity)
	testPlaybackStreamStorage(t, s, ctx, "Bearer "+token, sessionID, assetID, tokenID, read, identity)

	// Saved settings are scoped by user + profile, never by device alone.
	profile := identity()
	if _, err = pool.Exec(ctx, `INSERT INTO stream_preferences(owner_id,profile_id,version,preferences) VALUES($1,$2,7,'{"mode":"original"}'::json)`, owner, profile); err != nil {
		t.Fatal(err)
	}
	quality, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	view, err := playbackQualityView(ctx, quality, owner, &profile, nil)
	if err != nil || playbackInteger(view["version"]) != 7 || view["preferences"].(map[string]any)["mode"] != "original" {
		t.Fatal("stored quality profile failed")
	}
	view, err = playbackQualityView(ctx, quality, "synthetic-foreign-owner", &profile, nil)
	if err != nil || playbackInteger(view["version"]) != 0 {
		t.Fatal("foreign quality settings leaked")
	}
	_ = quality.Rollback(ctx)

	if _, err = pool.Exec(ctx, `UPDATE api_tokens SET revoked=true WHERE id=$1`, tokenID); err != nil {
		t.Fatal(err)
	}
	_, err = execute(cmd, hash)
	if !errors.Is(err, errUnauthorized) {
		t.Fatal("revoked token replay succeeded")
	}
	t.Log("PostgreSQL: occurrences, revisions, live replay, permissions, duration/availability, atomic rollback, CAS, 40 concurrent commands and quality owner/profile verified")
}
