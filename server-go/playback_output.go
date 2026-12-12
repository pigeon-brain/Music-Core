package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"math"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5"
)

const playbackLeaseSeconds = 15

type playbackOutputMutation struct {
	Playback     playbackMutation
	Accepted     bool
	LeaseToken   any
	LeaseSeconds float64
}

// Model integers may be larger than PostgreSQL's counters. Compare exactly;
// never let Int64's overflow result turn an invalid fence into a valid one.
func playbackIntegerCompare(left, right any) (int, bool) {
	a, ae := playbackCounter(left)
	b, be := playbackCounter(right)
	if ae != nil || be != nil {
		return 0, false
	}
	return a.Cmp(b), true
}

func playbackCounter(value any) (*big.Int, error) {
	switch number := value.(type) {
	case int:
		return big.NewInt(int64(number)), nil
	case int64:
		return big.NewInt(number), nil
	default:
		return tracksInteger(value, true)
	}
}

func playbackIntegerEqual(left, right any) bool {
	comparison, valid := playbackIntegerCompare(left, right)
	return valid && comparison == 0
}

func playbackLeaseToken(secret []byte, sessionID, commandID string) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("music-playback-lease/v1:" + sessionID + ":" + commandID))
	return hex.EncodeToString(mac.Sum(nil))
}

func playbackLeaseDigest(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func playbackLeaseRemaining(row map[string]any, now time.Time) float64 {
	expires, _ := playbackNumber(row["lease_until"])
	return math.Max(0, expires-float64(now.UnixMicro())/1e6)
}

func playbackVerifyLease(row, body map[string]any, now time.Time) error {
	token, _ := body["lease_token"].(string)
	stored, _ := row["lease_digest"].(string)
	digest := playbackLeaseDigest(token)
	if !playbackViewConnected(row, now) || !playbackIntegerEqual(body["generation"], row["output_generation"]) || subtle.ConstantTimeCompare([]byte(digest), []byte(stored)) != 1 {
		return &coreHTTPError{409, "출력 연결이 만료됐거나 다른 기기로 바뀌었습니다."}
	}
	return nil
}

func playbackClaimState(row, body map[string]any, secret []byte, now time.Time) (map[string]any, error) {
	if !playbackIntegerEqual(body["expected_version"], row["version"]) {
		return nil, &coreHTTPError{409, "출력 상태가 변경됐습니다. 최신 세션을 확인하세요."}
	}
	if playbackViewConnected(row, now) && row["output_id"] != body["client_id"] && body["takeover"] != true {
		return nil, &coreHTTPError{409, "다른 기기가 재생을 담당하고 있습니다. 출력을 전환하려면 명시적으로 선택하세요."}
	}
	checkpoint, reconnect := body["reconnect"].(map[string]any)
	if reconnect && (row["output_id"] != body["client_id"] || playbackViewConnected(row, now) ||
		row["current_entry_id"] == nil || row["desired_state"] == "stopped" ||
		body["takeover"] == true || body["selection_id"] != nil || body["paused_only"] == true) {
		return nil, &coreHTTPError{409, "이 기기의 기존 출력을 복구할 수 없습니다."}
	}
	sessionID, _ := row["id"].(string)
	commandID, _ := body["command_id"].(string)
	state := playbackClone(row).(map[string]any)
	playbackCancelContinuation(state)
	state["output_id"], state["output_label"] = body["client_id"], body["label"]
	state["output_generation"] = playbackInteger(row["output_generation"]) + 1
	state["lease_digest"] = playbackLeaseDigest(playbackLeaseToken(secret, sessionID, commandID))
	state["lease_until"] = float64(now.UnixMicro())/1e6 + playbackLeaseSeconds
	state["report_sequence"], state["reported_at"], state["reported_error"] = 0, nil, nil
	state["desired_position"] = playbackPosition(row)
	if reconnect {
		state["desired_position"] = checkpoint["position"]
		if checkpoint["paused"] == true {
			state["desired_state"] = "paused"
		}
	}
	playbackBump(state, true)
	return state, nil
}

func playbackClaimLease(row, receipt, body map[string]any, secret []byte, now time.Time) (any, float64) {
	sessionID, _ := row["id"].(string)
	commandID, _ := body["command_id"].(string)
	token := playbackLeaseToken(secret, sessionID, commandID)
	stored, _ := row["lease_digest"].(string)
	if playbackViewConnected(row, now) && row["output_id"] == body["client_id"] && playbackIntegerEqual(row["output_generation"], receipt["output_generation"]) && subtle.ConstantTimeCompare([]byte(stored), []byte(playbackLeaseDigest(token))) == 1 {
		return token, playbackLeaseRemaining(row, now)
	}
	return nil, 0
}

// A repeated sequence never extends the lease or writes listening history.
func playbackReportPreflight(row, body map[string]any, now time.Time) (bool, error) {
	if err := playbackVerifyLease(row, body, now); err != nil {
		return false, err
	}
	comparison, valid := playbackIntegerCompare(body["sequence"], row["report_sequence"])
	if !valid {
		return false, errPlaybackSessionUnsupported
	}
	if comparison <= 0 {
		return false, nil
	}
	if !playbackIntegerEqual(body["transport_revision"], row["transport_revision"]) || body["entry_id"] != row["current_entry_id"] {
		return false, &coreHTTPError{409, "재생 명령이 변경됐습니다. 최신 상태를 적용한 뒤 다시 보고하세요."}
	}
	if (body["state"] == "playing" || body["state"] == "ended") && (row["desired_state"] != "playing" || row["current_entry_id"] == nil) {
		return false, &coreHTTPError{409, "요청된 재생 상태와 기기 상태가 다릅니다."}
	}
	return true, nil
}

func playbackTagDuration(value any) (float64, bool) {
	if boolean, ok := value.(bool); ok {
		if boolean {
			return 1, true
		}
		return 0, true
	}
	return playbackNumber(value)
}

func playbackListening(row map[string]any, position, timestamp float64, ended bool, durationValue any, eventExists bool) (float64, bool, error) {
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return 0, false, err
	}
	current := playbackIndex(queue, row["current_entry_id"]) >= 0
	listened, _ := playbackNumber(row["listened_seconds"])
	if current && row["reported_at"] != nil && playbackIntegerEqual(row["reported_revision"], row["transport_revision"]) && row["reported_entry_id"] == row["current_entry_id"] && row["reported_state"] == "playing" {
		reported, _ := playbackNumber(row["reported_position"])
		at, _ := playbackNumber(row["reported_at"])
		delta, wall := position-reported, math.Max(0, timestamp-at)
		if delta > 0 && delta <= wall+1 {
			listened += math.Min(delta, wall)
		}
	}
	if current {
		duration, valid := playbackTagDuration(durationValue)
		if valid && duration > 0 {
			if position > duration+1 {
				return 0, false, &coreHTTPError{400, "보고한 재생 위치가 곡 길이를 벗어났습니다."}
			}
			if ended && position < math.Max(0, duration-1) {
				return 0, false, &coreHTTPError{400, "곡이 끝나기 전에 종료를 보고할 수 없습니다."}
			}
			return listened, listened >= math.Min(duration/2, 240) && !eventExists, nil
		}
	}
	return listened, false, nil
}

func playbackReportState(row, body map[string]any, duration any, eventExists bool, now time.Time, newID func() string, shuffle func([]map[string]any)) (map[string]any, bool, bool, error) {
	accepted, err := playbackReportPreflight(row, body, now)
	if err != nil || !accepted {
		return nil, accepted, false, err
	}
	position, valid := playbackNumber(body["position"])
	if !valid {
		return nil, false, false, errPlaybackSessionUnsupported
	}
	timestamp := float64(now.UnixMicro()) / 1e6
	listened, event, err := playbackListening(row, position, timestamp, body["state"] == "ended", duration, eventExists)
	if err != nil {
		return nil, false, false, err
	}
	state := playbackClone(row).(map[string]any)
	state["report_sequence"], state["reported_entry_id"], state["reported_revision"] = body["sequence"], row["current_entry_id"], row["transport_revision"]
	state["reported_state"], state["reported_position"], state["reported_at"], state["reported_error"] = body["state"], body["position"], timestamp, body["error"]
	state["lease_until"], state["updated_at"], state["listened_seconds"] = timestamp+playbackLeaseSeconds, playbackStamp(now), listened
	if body["state"] == "ended" {
		if err = playbackAdvance(state, false, true, now, newID, shuffle); err != nil {
			return nil, false, false, err
		}
		state["version"] = playbackInteger(row["version"]) + 1
	} else if body["state"] == "error" || body["state"] == "blocked" {
		config, _ := state["auto_dj"].(map[string]any)
		if tracksTruth(config["continuation"]) {
			playbackCancelContinuation(state)
			state["version"] = playbackInteger(row["version"]) + 1
		}
	}
	queueVersion := playbackInteger(row["queue_version"])
	if !playbackJSONEqual(row["queue"], state["queue"]) {
		queueVersion++
	}
	state["queue_version"] = queueVersion
	return state, true, event, nil
}

func playbackRecoverState(row map[string]any, now time.Time) map[string]any {
	state := playbackClone(row).(map[string]any)
	state["desired_position"] = playbackPosition(row)
	state["desired_state"] = "stopped"
	if tracksTruth(row["current_entry_id"]) {
		state["desired_state"] = "paused"
	}
	for _, key := range []string{"version", "transport_revision", "seek_revision", "output_generation"} {
		state[key] = playbackInteger(row[key]) + 1
	}
	state["lease_digest"], state["lease_until"], state["reported_state"] = nil, nil, "interrupted"
	playbackCancelContinuation(state)
	state["updated_at"] = playbackStamp(now)
	return state
}

func playbackEntropy() (func() string, func([]map[string]any), *error) {
	var failure error
	newID := func() string {
		id, err := documentID()
		if err != nil {
			failure = err
		}
		return id
	}
	shuffle := func(entries []map[string]any) {
		for i := len(entries) - 1; i > 0; i-- {
			number, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
			if err != nil {
				failure = err
				return
			}
			j := int(number.Int64())
			entries[i], entries[j] = entries[j], entries[i]
		}
	}
	return newID, shuffle, &failure
}

func (s *server) playbackRefresh(ctx context.Context, authorization, sessionID string) (map[string]any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	row, err := playbackOwned(ctx, tx, actor, actor.Digest == hex.EncodeToString(s.adminDigest[:]), sessionID, false)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return row, nil
}

func (s *server) executePlaybackClaim(ctx context.Context, authorization, sessionID string, body map[string]any) (playbackOutputMutation, error) {
	var result playbackOutputMutation
	registry := &s.outputRegistry
	registry.mu.Lock()
	defer registry.mu.Unlock()
	digest, err := playbackIdentityHash("claim_output", body)
	if err != nil {
		return result, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return result, err
	}
	row, err := playbackOwned(ctx, tx, actor, actor.Digest == hex.EncodeToString(s.adminDigest[:]), sessionID, true)
	if err != nil {
		return result, err
	}
	commandID, ok := body["command_id"].(string)
	if !ok {
		return result, errPlaybackSessionUnsupported
	}
	receipt, err := playbackSavedReceipt(ctx, tx, sessionID, commandID, digest)
	if err != nil {
		return result, err
	}
	duplicate := receipt != nil
	if !duplicate {
		now := time.Now()
		if err = registry.claimAllowed(row, body, now); err != nil {
			return result, err
		}
		state, err := playbackClaimState(row, body, s.mediaSecret, now)
		if err != nil {
			return result, err
		}
		receipt, err = playbackCommitCommand(ctx, tx, row, state, commandID, digest, "claim_output", now)
		if err != nil {
			return result, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return result, err
	}
	if !duplicate {
		if body["selection_id"] != nil {
			delete(registry.selections, sessionID)
		}
		if s.playback != nil {
			s.playback.events.notifyOutputs(actor.User, sessionID)
		}
	}
	row, err = s.playbackRefresh(ctx, authorization, sessionID)
	if err != nil {
		return result, err
	}
	token, remaining := playbackClaimLease(row, receipt, body, s.mediaSecret, time.Now())
	return playbackOutputMutation{Playback: playbackMutation{row, receipt, duplicate}, LeaseToken: token, LeaseSeconds: remaining}, nil
}

type playbackListenFacts struct {
	Duration    any
	Recording   string
	EventExists bool
}

func readPlaybackListenFacts(ctx context.Context, tx pgx.Tx, row map[string]any) (playbackListenFacts, error) {
	var facts playbackListenFacts
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return facts, err
	}
	index := playbackIndex(queue, row["current_entry_id"])
	if index < 0 {
		return facts, nil
	}
	var raw []byte
	err = tx.QueryRow(ctx, `SELECT f.tags,r.recording_id,EXISTS(SELECT 1 FROM listen_events WHERE event_id=$2) FROM file_assets f JOIN release_tracks r ON r.id=f.release_track_id WHERE f.id=$1`, queue[index]["asset_id"], row["playback_id"]).Scan(&raw, &facts.Recording, &facts.EventExists)
	if err != nil {
		return facts, err
	}
	var tags map[string]any
	if !documentJSONUnicode(raw) {
		return facts, errPlaybackSessionUnsupported
	}
	if err = tracksDecode(raw, &tags); err != nil {
		return facts, err
	}
	facts.Duration = tags["duration"]
	return facts, nil
}

func insertPlaybackListenEvent(ctx context.Context, tx pgx.Tx, row map[string]any, recording string, listened float64) error {
	_, err := tx.Exec(ctx, `INSERT INTO listen_events(event_id,user_id,recording_id,source,session_id,played_at,listened_seconds) VALUES($1,$2,$3,'core-browser-endpoint',$4,$5,$6)`, row["playback_id"], row["owner_id"], recording, row["id"], row["playback_started_at"], listened)
	return err
}

func (s *server) executePlaybackReport(ctx context.Context, authorization, sessionID string, body map[string]any) (playbackOutputMutation, error) {
	var result playbackOutputMutation
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return result, err
	}
	row, err := playbackOwned(ctx, tx, actor, actor.Digest == hex.EncodeToString(s.adminDigest[:]), sessionID, true)
	if err != nil {
		return result, err
	}
	now := time.Now()
	accepted, err := playbackReportPreflight(row, body, now)
	if err != nil {
		return result, err
	}
	if !accepted {
		if err = tx.Commit(ctx); err != nil {
			return result, err
		}
		return playbackOutputMutation{Playback: playbackMutation{Row: row}, LeaseSeconds: playbackLeaseRemaining(row, time.Now())}, nil
	}
	facts, err := readPlaybackListenFacts(ctx, tx, row)
	if err != nil {
		return result, err
	}
	newID, shuffle, entropyErr := playbackEntropy()
	state, _, event, err := playbackReportState(row, body, facts.Duration, facts.EventExists, now, newID, shuffle)
	if err != nil {
		return result, err
	}
	if *entropyErr != nil {
		return result, *entropyErr
	}
	if err = playbackWriteState(ctx, tx, row, state, true); err != nil {
		return result, err
	}
	if event {
		position, _ := playbackNumber(body["position"])
		// Advance may reset listened_seconds for the next occurrence. The event
		// belongs to the old playback and uses its accumulated listening time.
		listened, _, err := playbackListening(row, position, float64(now.UnixMicro())/1e6, body["state"] == "ended", facts.Duration, facts.EventExists)
		if err != nil {
			return result, err
		}
		if err = insertPlaybackListenEvent(ctx, tx, row, facts.Recording, listened); err != nil {
			return result, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return result, err
	}
	row, err = s.playbackRefresh(ctx, authorization, sessionID)
	if err != nil {
		return result, err
	}
	return playbackOutputMutation{Playback: playbackMutation{Row: row}, Accepted: true, LeaseSeconds: playbackLeaseSeconds}, nil
}

// Startup-only boundary: the caller must be the single output owner, before
// accepting requests. This is intentionally not run by the proxy pilot.
func (s *server) recoverPlaybackOutputs(ctx context.Context) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT id FROM playback_sessions WHERE output_id IS NOT NULL ORDER BY id`)
	if err != nil {
		return 0, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		ids = append(ids, id)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		var raw []byte
		if err = tx.QueryRow(ctx, `SELECT row_to_json(p) FROM playback_sessions p WHERE id=$1 AND output_id IS NOT NULL FOR UPDATE`, id).Scan(&raw); errors.Is(err, pgx.ErrNoRows) {
			continue
		} else if err != nil {
			return 0, err
		}
		row, err := playbackDecodeRow(raw)
		if err != nil {
			return 0, err
		}
		if err = playbackWriteState(ctx, tx, row, playbackRecoverState(row, time.Now()), false); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(ids), nil
}
