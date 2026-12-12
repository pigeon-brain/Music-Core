package main

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// A saved digest is sufficient for background work; never retain or fabricate
// a bearer token. Bind non-admin tokens to both the digest and session owner.
func (s *server) playbackBackgroundActor(ctx context.Context, tx pgx.Tx, owner, digest string) (principal, error) {
	actor := principal{User: owner, Digest: digest, Libraries: []string{}}
	decoded, err := hex.DecodeString(digest)
	if err != nil || len(decoded) != 32 {
		return actor, &coreHTTPError{403, "AutoDJ 인증이 만료됐습니다."}
	}
	if owner == "owner" && subtle.ConstantTimeCompare([]byte(digest), []byte(hex.EncodeToString(s.adminDigest[:]))) == 1 {
		rows, err := tx.Query(ctx, `SELECT id FROM libraries ORDER BY id`)
		if err != nil {
			return actor, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return actor, err
			}
			actor.Libraries = append(actor.Libraries, id)
		}
		return actor, rows.Err()
	}
	var ids []byte
	err = tx.QueryRow(ctx, `SELECT library_ids FROM api_tokens WHERE digest=$1 AND user_id=$2 AND revoked=false`, digest, owner).Scan(&ids)
	if errors.Is(err, pgx.ErrNoRows) {
		return actor, &coreHTTPError{403, "AutoDJ 인증이 만료됐습니다."}
	}
	if err != nil {
		return actor, err
	}
	if err = json.Unmarshal(ids, &actor.Libraries); err != nil {
		return actor, err
	}
	return actor, nil
}

func playbackAutoDJLoad(ctx context.Context, tx pgx.Tx, id string, lock bool) (map[string]any, error) {
	query := `SELECT row_to_json(p) FROM playback_sessions p WHERE id=$1`
	if lock {
		query += ` FOR UPDATE`
	}
	var raw []byte
	err := tx.QueryRow(ctx, query, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return playbackDecodeRow(raw)
}

// Eligibility/repeat checks precede credential lookup, but recipe parsing and
// source allocation follow it, matching the actual Python refill order.
func playbackAutoDJDue(row map[string]any, now time.Time) (bool, error) {
	if row == nil {
		return false, nil
	}
	config, _ := row["auto_dj"].(map[string]any)
	if !tracksTruth(config["enabled"]) || !playbackViewConnected(row, now) {
		return false, nil
	}
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return false, err
	}
	if row["desired_state"] != "playing" && !playbackAutoDJAwaiting(row, queue, now) {
		return false, nil
	}
	if row["repeat_mode"] != "off" || tracksTruth(row["shuffled"]) {
		return false, errors.New("반복과 셔플을 끄면 다시 채웁니다.")
	}
	index := playbackIndex(queue, row["current_entry_id"])
	return index >= 0 && int64(len(queue)-index-1) <= playbackInteger(config["low_water"]), nil
}

// Convert only changed, allowlisted fields through the actual table row type.
// JSON is decoded once by PostgreSQL; bigint counters never pass through float.
// The final write repeats the time-sensitive lease/continuation checks.
func playbackAutoDJWrite(ctx context.Context, tx pgx.Tx, row, state map[string]any, plan *playbackAutoDJRefillPlan, now time.Time) (bool, error) {
	changed := map[string]any{}
	keys := []string{}
	for key, value := range state {
		if playbackJSONEqual(row[key], value) {
			continue
		}
		if !playbackMutableColumns[key] {
			return false, errors.New("immutable AutoDJ session field")
		}
		keys = append(keys, key)
		changed[key] = value
	}
	if len(keys) == 0 {
		return false, nil
	}
	sort.Strings(keys)
	columns := make([]string, len(keys))
	for i, key := range keys {
		columns[i] = `"` + key + `"`
	}
	raw, err := json.Marshal(changed)
	if err != nil {
		return false, err
	}
	version, err := playbackCounter(row["version"])
	if err != nil || !version.IsInt64() {
		return false, errPlaybackSessionUnsupported
	}
	args := []any{row["id"], version.Int64(), json.RawMessage(raw)}
	guard := ` WHERE p.id=$1 AND p.version=$2`
	if plan != nil {
		args = append(args, float64(now.UnixNano())/1e9)
		guard += ` AND p.lease_until>$4`
		if plan.Waiting {
			guard += ` AND (p.auto_dj->'continuation'->>'expires_at')::double precision>$4`
		}
	}
	sql := `UPDATE playback_sessions p SET (` + strings.Join(columns, ",") + `)=(SELECT ` + strings.Join(columns, ",") + ` FROM json_populate_record(NULL::playback_sessions,$3::json))` + guard
	result, err := tx.Exec(ctx, sql, args...)
	return result.RowsAffected() == 1, err
}

// Refresh error state under a row lock, retaining any same-version output
// report/continuation changes. An older command version cannot be overwritten.
func (s *server) recordPlaybackAutoDJError(ctx context.Context, original map[string]any, message string, disable bool) (time.Duration, error) {
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return 30 * time.Second, err
	}
	defer tx.Rollback(ctx)
	row, err := playbackAutoDJLoad(ctx, tx, original["id"].(string), true)
	if err != nil {
		return 30 * time.Second, err
	}
	if row == nil || row["owner_id"] != original["owner_id"] || !playbackPreparedEqual(row["version"], original["version"]) {
		return 30 * time.Second, nil
	}
	now := time.Now().UTC()
	state, err := playbackAutoDJErrorState(row, message, disable, now)
	if err != nil {
		return 30 * time.Second, err
	}
	if state == nil {
		return 30 * time.Second, nil
	}
	written, err := playbackAutoDJWrite(ctx, tx, row, state, nil, now)
	if err != nil {
		return 30 * time.Second, err
	}
	if !written {
		return 30 * time.Second, nil
	}
	if err = tx.Commit(ctx); err != nil {
		return 30 * time.Second, err
	}
	s.publishPlaybackAutoDJ(state, now)
	return 30 * time.Second, nil
}

// Only the event fingerprint is needed here. Do not hydrate the whole queue
// again just to tell Controllers that their session/queue version changed.
func (s *server) publishPlaybackAutoDJ(row map[string]any, now time.Time) {
	if s.playback == nil {
		return
	}
	connected := playbackViewConnected(row, now)
	observed := any("offline")
	if connected {
		observed = "pending"
		if playbackViewNumberEqual(row["reported_revision"], row["transport_revision"]) && playbackJSONEqual(row["reported_entry_id"], row["current_entry_id"]) {
			observed = row["reported_state"]
		}
	}
	view := map[string]any{"id": row["id"], "version": row["version"], "queue_version": row["queue_version"], "transport_revision": row["transport_revision"], "seek_revision": row["seek_revision"], "observed_state": observed, "position": playbackPosition(row), "output": map[string]any{"id": row["output_id"], "generation": row["output_generation"], "connected": connected}}
	s.playback.events.publish(row["owner_id"].(string), view)
}

func (s *server) listPlaybackAutoDJCandidates(ctx context.Context) ([]string, error) {
	now := float64(time.Now().UnixNano()) / 1e9
	rows, err := s.pool.Query(ctx, `SELECT id FROM playback_sessions WHERE (auto_dj->>'enabled')::boolean=true AND lease_until>$1 AND (desired_state='playing' OR (desired_state='stopped' AND (auto_dj->'continuation'->>'expires_at')::double precision>$1)) ORDER BY id`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *server) refillPlaybackAutoDJ(ctx context.Context, sessionID string) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return 30 * time.Second, err
	}
	row, err := playbackAutoDJLoad(ctx, tx, sessionID, false)
	var plan *playbackAutoDJRefillPlan
	var seedTitle any = ""
	var owner, digest string
	message := ""
	disable := false
	prepare := func() error {
		defer tx.Rollback(ctx)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		due, err := playbackAutoDJDue(row, now)
		if err != nil {
			message = err.Error()
			return err
		}
		if !due {
			return nil
		}
		config := row["auto_dj"].(map[string]any)
		owner, _ = row["owner_id"].(string)
		digest, _ = config["credential_digest"].(string)
		actor, err := s.playbackBackgroundActor(ctx, tx, owner, digest)
		admin := actor.Digest == hex.EncodeToString(s.adminDigest[:])
		if err == nil {
			_, err = playbackOwned(ctx, tx, actor, admin, sessionID, false)
		}
		if err != nil {
			var httpErr *coreHTTPError
			if errors.As(err, &httpErr) {
				message = "접근 권한 또는 저장된 믹스의 연결을 확인하세요."
				disable = httpErr.Status == 401 || httpErr.Status == 403 || httpErr.Status == 404
			}
			return err
		}
		plan, err = playbackAutoDJRefillSnapshot(row, now)
		if err != nil {
			return err
		}
		if plan == nil {
			return nil
		}
		if plan.Seed != nil {
			found, err := playbackLoadAssets(ctx, tx, actor, admin, []map[string]any{plan.Seed}, true)
			if err != nil {
				return err
			}
			title := found[plan.Seed["asset_id"].(string)].Metadata["title"]
			if tracksTruth(title) {
				seedTitle = playbackClone(title)
			}
		}
		return tx.Commit(ctx)
	}
	if err = prepare(); err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if message == "" {
			message = "추천 후보를 불러오지 못했습니다. 잠시 후 다시 시도합니다."
			var httpErr *coreHTTPError
			if errors.As(err, &httpErr) {
				message = "접근 권한 또는 저장된 믹스의 연결을 확인하세요."
				disable = httpErr.Status == 401 || httpErr.Status == 403 || httpErr.Status == 404
			}
		}
		if row == nil {
			return 30 * time.Second, err
		}
		return s.recordPlaybackAutoDJError(ctx, row, message, disable)
	}
	if plan == nil {
		return 0, nil
	}
	seed, err := documentID()
	if err != nil {
		return 30 * time.Second, err
	}
	body := discoveryPreviewInput{Recipe: plan.Settings, Seed: seed, RecentAssetIDs: plan.Recent,
		RecentAdditionRecordings: autoDJExcludedRecordings(plan.Config, int(playbackInteger(plan.Settings["exclude_recent"])))}
	authenticate := func(ctx context.Context, tx pgx.Tx) (principal, error) {
		actor, err := s.playbackBackgroundActor(ctx, tx, owner, digest)
		if err == nil {
			_, err = playbackOwned(ctx, tx, actor, actor.Digest == hex.EncodeToString(s.adminDigest[:]), sessionID, false)
		}
		return actor, err
	}
	preview, err := s.previewDiscoveryAs(ctx, authenticate, body, plan.Exclude, plan.Targets)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		var httpErr *coreHTTPError
		if errors.As(err, &httpErr) {
			return s.recordPlaybackAutoDJError(ctx, row, "접근 권한 또는 저장된 믹스의 연결을 확인하세요.", httpErr.Status == 401 || httpErr.Status == 403 || httpErr.Status == 404)
		}
		return s.recordPlaybackAutoDJError(ctx, row, "추천 후보를 불러오지 못했습니다. 잠시 후 다시 시도합니다.", false)
	}
	if len(preview["items"].([]any)) == 0 {
		_, failure := playbackAutoDJRefillState(row, plan, preview, seedTitle, time.Now().UTC(), func() string { return "" })
		if failure == nil {
			return 30 * time.Second, errPlaybackSessionUnsupported
		}
		return s.recordPlaybackAutoDJError(ctx, row, failure.Error(), false)
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	tx, err = s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return 30 * time.Second, err
	}
	defer tx.Rollback(ctx)
	fresh, err := playbackAutoDJLoad(ctx, tx, sessionID, true)
	if err != nil {
		return 30 * time.Second, err
	}
	now := time.Now().UTC()
	if !playbackAutoDJRefillMatches(fresh, plan, now) || fresh["owner_id"] != owner {
		return 0, nil
	}
	actor, err := s.playbackBackgroundActor(ctx, tx, owner, digest)
	admin := actor.Digest == hex.EncodeToString(s.adminDigest[:])
	if err == nil {
		_, err = playbackOwned(ctx, tx, actor, admin, sessionID, false)
	}
	if err != nil {
		var httpErr *coreHTTPError
		if !errors.As(err, &httpErr) {
			return 30 * time.Second, err
		}
		// Return the pool connection before the separate, version-guarded error CAS.
		_ = tx.Rollback(ctx)
		return s.recordPlaybackAutoDJError(ctx, fresh, "AutoDJ 접근 권한이 만료됐습니다.", true)
	}
	idErr := error(nil)
	newID := func() string {
		id, err := documentID()
		if err != nil {
			idErr = err
		}
		return id
	}
	state, err := playbackAutoDJRefillState(fresh, plan, preview, seedTitle, now, newID)
	if err != nil {
		_ = tx.Rollback(ctx)
		return s.recordPlaybackAutoDJError(ctx, fresh, err.Error(), false)
	}
	if idErr != nil {
		return 30 * time.Second, idErr
	}
	if state == nil {
		return 0, nil
	}
	entries := make([]map[string]any, len(preview["items"].([]any)))
	for i, item := range preview["items"].([]any) {
		entries[i] = map[string]any{"asset_id": item.(map[string]any)["track"].(map[string]any)["id"]}
	}
	if _, err = playbackLoadAssets(ctx, tx, actor, admin, entries, true); err != nil {
		return 30 * time.Second, err
	}
	if err := recordAutoDJAdditions(state, preview["items"].([]any), now); err != nil {
		return 30 * time.Second, err
	}
	written, err := playbackAutoDJWrite(ctx, tx, fresh, state, plan, time.Now().UTC())
	if err != nil {
		return 30 * time.Second, err
	}
	if !written {
		return 0, nil
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if err = tx.Commit(ctx); err != nil {
		return 30 * time.Second, err
	}
	s.publishPlaybackAutoDJ(state, time.Now().UTC())
	return 2 * time.Second, nil
}
