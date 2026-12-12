package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// The complete output owner supplies one runtime for ticket negotiation,
// reports and prepared transitions. These methods are not pilot proxy routes.
type playbackStreamAsset struct {
	Asset      playbackAsset
	Media      mediaAsset
	Hash       string
	HashIsNull bool
}

func readPlaybackStreamAsset(ctx context.Context, tx pgx.Tx, actor principal, administrator bool, entry map[string]any) (playbackStreamAsset, error) {
	var result playbackStreamAsset
	assets, err := playbackLoadAssets(ctx, tx, actor, administrator, []map[string]any{entry}, false)
	if err != nil {
		return result, err
	}
	id, _ := entry["asset_id"].(string)
	result.Asset = assets[id]
	result.Media, err = readMediaAsset(ctx, tx, id)
	if err != nil {
		return result, err
	}
	var hash *string
	err = tx.QueryRow(ctx, `SELECT content_hash FROM file_assets WHERE id=$1`, id).Scan(&hash)
	result.HashIsNull = hash == nil
	if hash != nil {
		result.Hash = *hash
	}
	return result, err
}

func playbackCheckOriginal(asset playbackStreamAsset) error {
	if !asset.Asset.Available {
		return &coreHTTPError{409, "음악 파일 연결을 확인하세요."}
	}
	if asset.Media.Remote {
		return errMediaLegacy
	}
	file, err := openOriginal(asset.Media.Root, asset.Media.Identity, asset.Media.Relative, asset.Media.Size, asset.Media.Mtime)
	if errors.Is(err, errOriginalUnsupported) {
		return errMediaLegacy
	}
	if errors.Is(err, errOriginalChanged) {
		return &coreHTTPError{409, "원본이 변경됐습니다. 스캔 후 다운로드를 갱신하세요."}
	}
	if err != nil {
		return &coreHTTPError{409, "원본 폴더 또는 파일에 접근할 수 없습니다. 다시 스캔하세요."}
	}
	return file.Close()
}

// QualityService.runtime retains an old stream until a new stream is issued.
// The public view intentionally hides it. Prepare must inspect the raw stream
// so an existing conversion cannot be mistaken for a prepared original stream.
func playbackStreamRuntime(runtime *playbackQualityRuntime, row map[string]any, now time.Time) map[string]any {
	if runtime == nil {
		return nil
	}
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	session, _ := row["id"].(string)
	item, found := runtime.outputs[playbackQualityKey{session, playbackInteger(row["output_generation"])}]
	if !found || now.Sub(item.at) >= 120*time.Second {
		return map[string]any{}
	}
	result := map[string]any{}
	if item.context != nil {
		result["context"] = playbackQualityMap(item.context)
	}
	if item.stream != nil {
		result["stream"] = playbackQualityMap(item.stream)
	}
	return result
}

func playbackNextClaims(row, target map[string]any, digest, revision string, now time.Time) map[string]any {
	claims := playbackPreparedFence(row)
	entry := target["entry"].(map[string]any)
	claims["exp"] = float64(now.UnixMicro())/1e6 + playbackPreparedTTL
	claims["entry"], claims["playback"], claims["command"] = entry["id"], target["playback"], target["command"]
	claims["auth"], claims["revision"] = digest, revision
	return claims
}

func (s *server) playbackPreparedResponse(row, target map[string]any, asset playbackStreamAsset, digest string, now time.Time) (map[string]any, error) {
	claims := playbackNextClaims(row, target, digest, asset.Hash, now)
	binding := playbackClone(claims).(map[string]any)
	for _, key := range []string{"auth", "command", "revision"} {
		delete(binding, key)
	}
	revision, err := json.Marshal(asset.Hash)
	if err != nil {
		return nil, err
	}
	ticket, err := s.encodeMediaTicket(mediaClaims{Asset: asset.Asset.ID, Auth: digest, Expires: float64(now.Unix() + 21600), Playback: binding, Revision: revision})
	if err != nil {
		return nil, err
	}
	token, err := playbackPreparedIssue(s.mediaSecret, claims)
	if err != nil {
		return nil, err
	}
	entry := target["entry"].(map[string]any)
	return map[string]any{"next": map[string]any{
		"token": token, "command_id": target["command"], "expected_version": row["version"],
		"transport_revision": row["transport_revision"], "from_playback_id": row["playback_id"],
		"playback_id": target["playback"], "entry_id": entry["id"],
		"track":      map[string]any{"id": asset.Asset.ID, "metadata": asset.Asset.Metadata},
		"expires_in": playbackPreparedTTL, "url": "/api/media/" + asset.Asset.ID + "?ticket=" + ticket, "sha256": asset.Hash,
	}}, nil
}

func (s *server) preparePlaybackNext(ctx context.Context, authorization, sessionID string, body map[string]any, runtime *playbackQualityRuntime) (map[string]any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	admin := actor.Digest == hex.EncodeToString(s.adminDigest[:])
	row, err := playbackOwned(ctx, tx, actor, admin, sessionID, false)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if err = playbackVerifyLease(row, body, now); err != nil {
		return nil, err
	}
	if !playbackIntegerEqual(body["expected_version"], row["version"]) {
		return nil, &coreHTTPError{409, "큐가 변경됐습니다. 최신 상태를 확인하세요."}
	}
	target, err := playbackPreparedPlan(row, s.mediaSecret)
	if err != nil {
		return nil, err
	}
	if body["track_level_only"] == true {
		return s.preparePlaybackTrackLevel(ctx, tx, actor, row, target)
	}
	if target == nil {
		return map[string]any{"next": nil}, nil
	}
	asset, err := readPlaybackStreamAsset(ctx, tx, actor, admin, target["entry"].(map[string]any))
	if err != nil {
		return nil, err
	}
	if asset.Hash == "" {
		return map[string]any{"next": nil}, nil
	}
	if err = playbackCheckOriginal(asset); err != nil {
		return nil, err
	}
	current, _ := playbackStreamRuntime(runtime, row, now)["stream"].(map[string]any)
	if tracksTruth(current["profile"]) {
		return map[string]any{"next": nil}, nil
	}
	decision, err := decisionPlaybackQuality(ctx, tx, row, asset.Asset, nil, runtime, now)
	if err != nil {
		return nil, err
	}
	if tracksTruth(decision["profile"]) {
		return map[string]any{"next": nil}, nil
	}
	return s.playbackPreparedResponse(row, target, asset, actor.Digest, now)
}

func (s *server) preparePlaybackTrackLevel(ctx context.Context, tx pgx.Tx, actor principal, row, target map[string]any) (map[string]any, error) {
	result := map[string]any{"next": nil, "track_level_accepted": true}
	if target == nil || row["repeat_mode"] == "one" {
		return result, nil
	}
	entry := target["entry"].(map[string]any)
	id, _ := entry["asset_id"].(string)
	asset, err := readMediaAsset(ctx, tx, id)
	if err != nil {
		var unavailable *mediaFailure
		if errors.As(err, &unavailable) {
			return result, nil
		}
		return nil, err
	}
	if !hasLibrary(actor.Libraries, asset.Library) || validateTrackLevelAsset(asset) != nil {
		return result, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	result["track_level_accepted"] = s.trackLevels.warm(asset, s.trackLevelBinary())
	return result, nil
}

func playbackTransitionPreflight(row, body, claims, target map[string]any, digest string, now time.Time) error {
	invalid := &coreHTTPError{409, "다음 곡 승인이 만료됐거나 재생 명령이 변경됐습니다."}
	if !playbackPreparedMatches(row, claims, now) || !playbackIntegerEqual(body["expected_version"], row["version"]) || claims["auth"] != digest || target == nil {
		return invalid
	}
	entry := target["entry"].(map[string]any)
	if claims["entry"] != entry["id"] || claims["playback"] != target["playback"] || claims["command"] != target["command"] || body["command_id"] != target["command"] {
		return invalid
	}
	sequence, valid := playbackIntegerCompare(body["sequence"], row["report_sequence"])
	if !valid || sequence <= 0 {
		return invalid
	}
	return nil
}

func playbackTransitionSource(claims, decision map[string]any, revision string) error {
	if tracksTruth(decision["profile"]) {
		return &coreHTTPError{409, "전송 설정이 변경됐습니다. 다음 곡을 다시 요청하세요."}
	}
	if claims["revision"] != revision {
		return &coreHTTPError{409, "다음 곡 원본이 변경됐습니다. 최신 상태를 확인하세요."}
	}
	return nil
}

func playbackTransitionState(row, body, target map[string]any, duration, previousDuration any, eventExists bool, now time.Time) (map[string]any, float64, bool, error) {
	position, valid := playbackNumber(body["position"])
	if !valid {
		return nil, 0, false, errPlaybackSessionUnsupported
	}
	if length, valid := playbackTagDuration(duration); valid && length > 0 && position > length+1 {
		return nil, 0, false, &coreHTTPError{400, "보고한 재생 위치가 곡 길이를 벗어났습니다."}
	}
	previousPosition, valid := playbackNumber(body["previous_position"])
	if !valid {
		return nil, 0, false, errPlaybackSessionUnsupported
	}
	timestamp := float64(now.UnixMicro()) / 1e6
	listened, event, err := playbackListening(row, previousPosition, timestamp-position, true, previousDuration, eventExists)
	if err != nil {
		return nil, 0, false, err
	}
	state := playbackClone(row).(map[string]any)
	entry := target["entry"].(map[string]any)
	playbackCancelContinuation(state)
	playbackSelect(state, entry["id"], "playing", now, func() string { return target["playback"].(string) })
	state["queue"], state["playback_id"] = playbackClone(target["queue"]), target["playback"]
	state["desired_position"], state["reported_position"] = position, position
	state["report_sequence"], state["reported_entry_id"] = body["sequence"], entry["id"]
	state["reported_revision"], state["reported_state"] = state["transport_revision"], "loading"
	state["reported_error"], state["reported_at"] = nil, timestamp
	state["lease_until"], state["version"], state["updated_at"] = timestamp+playbackLeaseSeconds, playbackInteger(row["version"])+1, playbackStamp(now)
	queueVersion := playbackInteger(row["queue_version"])
	if !playbackJSONEqual(row["queue"], state["queue"]) {
		queueVersion++
	}
	state["queue_version"] = queueVersion
	return state, listened, event, nil
}

// State, listening event and idempotency receipt are committed together. The
// caller must roll back on any failure, including an event/receipt constraint.
func playbackCommitTransition(ctx context.Context, tx pgx.Tx, row, state, body map[string]any, digest string, facts playbackListenFacts, listened float64, event bool, now time.Time) (map[string]any, error) {
	if err := playbackWriteState(ctx, tx, row, state, true); err != nil {
		return nil, err
	}
	if event {
		if err := insertPlaybackListenEvent(ctx, tx, row, facts.Recording, listened); err != nil {
			return nil, err
		}
	}
	receipt := map[string]any{"command_id": body["command_id"], "action": "natural_transition", "applied_version": state["version"]}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO playback_command_receipts(session_id,command_id,request_hash,result,created_at) VALUES($1,$2,$3,$4,$5)`, row["id"], body["command_id"], digest, json.RawMessage(raw), playbackStamp(now))
	return receipt, err
}

func (s *server) executePlaybackTransition(ctx context.Context, authorization, sessionID string, body map[string]any, runtime *playbackQualityRuntime) (playbackOutputMutation, error) {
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
	admin := actor.Digest == hex.EncodeToString(s.adminDigest[:])
	row, err := playbackOwned(ctx, tx, actor, admin, sessionID, true)
	if err != nil {
		return result, err
	}
	if err = playbackVerifyLease(row, body, time.Now()); err != nil {
		return result, err
	}
	digest, err := playbackIdentityHash("natural_transition", body)
	if err != nil {
		return result, err
	}
	command, ok := body["command_id"].(string)
	if !ok {
		return result, errPlaybackSessionUnsupported
	}
	saved, err := playbackSavedReceipt(ctx, tx, sessionID, command, digest)
	if err != nil {
		return result, err
	}
	if saved != nil {
		if err = tx.Commit(ctx); err != nil {
			return result, err
		}
		row, err = s.playbackRefresh(ctx, authorization, sessionID)
		if err != nil {
			return result, err
		}
		return playbackOutputMutation{Playback: playbackMutation{Row: row, Receipt: saved, Duplicate: true}, LeaseSeconds: playbackLeaseRemaining(row, time.Now())}, nil
	}
	token, _ := body["prepared_token"].(string)
	claims, err := playbackPreparedVerify(s.mediaSecret, token)
	if err != nil {
		return result, err
	}
	target, err := playbackPreparedPlan(row, s.mediaSecret)
	if err != nil {
		return result, err
	}
	now := time.Now()
	if err = playbackTransitionPreflight(row, body, claims, target, actor.Digest, now); err != nil {
		return result, err
	}
	asset, err := readPlaybackStreamAsset(ctx, tx, actor, admin, target["entry"].(map[string]any))
	if err != nil {
		return result, err
	}
	if err = playbackCheckOriginal(asset); err != nil {
		return result, err
	}
	decision, err := decisionPlaybackQuality(ctx, tx, row, asset.Asset, nil, runtime, now)
	if err != nil {
		return result, err
	}
	if err = playbackTransitionSource(claims, decision, asset.Hash); err != nil {
		return result, err
	}
	facts, err := readPlaybackListenFacts(ctx, tx, row)
	if err != nil {
		return result, err
	}
	state, listened, event, err := playbackTransitionState(row, body, target, asset.Asset.Metadata["duration"], facts.Duration, facts.EventExists, now)
	if err != nil {
		return result, err
	}
	receipt, err := playbackCommitTransition(ctx, tx, row, state, body, digest, facts, listened, event, now)
	if err != nil {
		return result, err
	}
	if err = tx.Commit(ctx); err != nil {
		return result, err
	}
	row, err = s.playbackRefresh(ctx, authorization, sessionID)
	if err != nil {
		return result, err
	}
	if tracksTruth(playbackStreamRuntime(runtime, row, time.Now())["context"]) {
		stream := playbackQualityMap(decision)
		stream["start"] = 0
		runtime.remember(sessionID, playbackInteger(row["output_generation"]), row["playback_id"].(string), nil, stream, time.Now())
	}
	return playbackOutputMutation{Playback: playbackMutation{Row: row, Receipt: receipt}, LeaseSeconds: playbackLeaseSeconds}, nil
}
