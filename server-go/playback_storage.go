package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type playbackAsset struct {
	ID, LibraryID string
	Metadata      map[string]any
	Available     bool
	Credits       []any
	displayOnly   bool
}

type playbackMutation struct {
	Row       map[string]any
	Receipt   map[string]any
	Duplicate bool
}

// A resolver shares the authorized command transaction. Remote provider I/O
// must not be placed here; catalog/playlist/collection sources are stored data.
type playbackSourceResolver func(context.Context, pgx.Tx, principal, bool, map[string]any, time.Time) ([]string, map[string]any, error)

var playbackIntegerColumns = map[string]bool{
	"queue_version": true, "version": true, "transport_revision": true, "seek_revision": true,
	"output_generation": true, "report_sequence": true, "reported_revision": true,
}
var playbackFloatColumns = map[string]bool{
	"desired_position": true, "listened_seconds": true, "lease_until": true,
	"reported_position": true, "reported_at": true,
}
var playbackJSONColumns = map[string]bool{"queue": true, "ordered_ids": true, "auto_dj": true}
var playbackMutableColumns = map[string]bool{
	"queue": true, "queue_version": true, "repeat_mode": true, "shuffled": true, "ordered_ids": true, "auto_dj": true,
	"version": true, "transport_revision": true, "seek_revision": true, "current_entry_id": true,
	"desired_state": true, "desired_position": true, "playback_id": true, "playback_started_at": true,
	"listened_seconds": true, "output_id": true, "output_label": true, "output_generation": true,
	"lease_digest": true, "lease_until": true, "report_sequence": true, "reported_entry_id": true,
	"reported_revision": true, "reported_state": true, "reported_position": true, "reported_at": true,
	"reported_error": true, "updated_at": true,
}

func playbackNewRow(id, owner, name, playbackID string, now time.Time) map[string]any {
	return map[string]any{
		"id": id, "owner_id": owner, "name": name,
		"queue": []map[string]any{}, "queue_version": int64(1), "repeat_mode": "off", "shuffled": false,
		"ordered_ids": []string{}, "auto_dj": nil, "version": int64(1), "transport_revision": int64(1), "seek_revision": int64(1),
		"current_entry_id": nil, "desired_state": "stopped", "desired_position": float64(0),
		"playback_id": playbackID, "playback_started_at": playbackStamp(now), "listened_seconds": float64(0),
		"output_id": nil, "output_label": nil, "output_generation": int64(0), "lease_digest": nil, "lease_until": nil,
		"report_sequence": int64(0), "reported_entry_id": nil, "reported_revision": int64(0), "reported_state": "stopped",
		"reported_position": float64(0), "reported_at": nil, "reported_error": nil, "updated_at": playbackStamp(now),
	}
}

func playbackInsertSession(ctx context.Context, tx pgx.Tx, row map[string]any) error {
	keys := make([]string, 0, len(row))
	for key := range row {
		if key != "id" && key != "owner_id" && key != "name" && !playbackMutableColumns[key] {
			return errors.New("unsupported playback column")
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	columns, placeholders := []string{}, []string{}
	args := []any{}
	for _, key := range keys {
		value := row[key]
		if playbackJSONColumns[key] {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			value = json.RawMessage(raw)
		}
		columns = append(columns, `"`+key+`"`)
		args = append(args, value)
		placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
	}
	_, err := tx.Exec(ctx, `INSERT INTO playback_sessions (`+strings.Join(columns, ",")+`) VALUES (`+strings.Join(placeholders, ",")+`)`, args...)
	return err
}

func playbackDecodeRow(raw []byte) (map[string]any, error) {
	var row map[string]any
	if !documentJSONUnicode(raw) {
		return nil, errPlaybackSessionUnsupported
	}
	if err := tracksDecode(raw, &row); err != nil {
		return nil, err
	}
	if row == nil {
		return nil, errPlaybackSessionUnsupported
	}
	if _, err := playbackQueue(row["queue"]); err != nil {
		return nil, err
	}
	if _, err := playbackOrdered(row["ordered_ids"]); err != nil {
		return nil, err
	}
	return row, nil
}

func playbackAuthorize(ctx context.Context, tx pgx.Tx, actor principal, administrator bool, queue []map[string]any) error {
	ids := []string{}
	seen := map[string]bool{}
	for _, entry := range queue {
		id, ok := entry["asset_id"].(string)
		if !ok {
			return errPlaybackSessionUnsupported
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var count int64
	err := tx.QueryRow(ctx, `SELECT count(*) FROM file_assets WHERE id=ANY($1::varchar[]) AND ($2 OR library_id=ANY($3::varchar[]))`, ids, administrator, actor.Libraries).Scan(&count)
	if err != nil {
		return err
	}
	if count != int64(len(ids)) {
		return &coreHTTPError{403, "이 세션의 음악에 접근할 권한이 없습니다."}
	}
	return nil
}

func playbackReadOwned(ctx context.Context, tx pgx.Tx, actor principal, id string, lock bool) (map[string]any, error) {
	query := `SELECT row_to_json(p) FROM playback_sessions p WHERE p.id=$1 AND p.owner_id=$2`
	if lock {
		query += ` FOR UPDATE`
	}
	var raw []byte
	if err := tx.QueryRow(ctx, query, id, actor.User).Scan(&raw); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &coreHTTPError{404, "재생 세션을 찾을 수 없습니다."}
		}
		return nil, err
	}
	return playbackDecodeRow(raw)
}

func playbackOwned(ctx context.Context, tx pgx.Tx, actor principal, administrator bool, id string, lock bool) (map[string]any, error) {
	row, err := playbackReadOwned(ctx, tx, actor, id, lock)
	if err != nil {
		return nil, err
	}
	queue, _ := playbackQueue(row["queue"])
	if err = playbackAuthorize(ctx, tx, actor, administrator, queue); err != nil {
		return nil, err
	}
	return row, nil
}

type playbackAssetOptions struct {
	requireAvailable bool
	artistIndex      bool
	creditsFor       string
	displayQueue     bool
}

func playbackReadAssetMetadata(raw []byte) (map[string]any, error) {
	var metadata map[string]any
	if !documentJSONUnicode(raw) {
		return nil, errPlaybackSessionUnsupported
	}
	if err := tracksDecode(raw, &metadata); err != nil {
		return nil, err
	}
	if metadata == nil {
		return nil, errPlaybackSessionUnsupported
	}
	return metadata, nil
}

// Noncurrent queue tags go straight to JSON. Keep their representation and
// validate the entire object without decoding unused values into Go objects.
func playbackReadMetadataSubset(raw []byte, fields []string) (map[string]any, error) {
	if !documentJSONUnicode(raw) {
		return nil, errPlaybackSessionUnsupported
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	if values == nil {
		return nil, errPlaybackSessionUnsupported
	}
	metadata := make(map[string]any, min(len(values), len(fields)))
	for _, key := range fields {
		if value, exists := values[key]; exists {
			metadata[key] = value
		}
	}
	return metadata, nil
}

// Commands and stream decisions read raw tags.
func playbackLoadAssets(ctx context.Context, tx pgx.Tx, actor principal, administrator bool, entries []map[string]any, requireAvailable bool) (map[string]playbackAsset, error) {
	return playbackQueryAssets(ctx, tx, actor, administrator, entries, playbackAssetOptions{requireAvailable: requireAvailable})
}

func playbackQueryAssets(ctx context.Context, tx pgx.Tx, actor principal, administrator bool, entries []map[string]any, options playbackAssetOptions) (map[string]playbackAsset, error) {
	ids := []string{}
	seen := map[string]bool{}
	for _, entry := range entries {
		id, ok := entry["asset_id"].(string)
		if !ok {
			return nil, errPlaybackSessionUnsupported
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	found := map[string]playbackAsset{}
	if len(ids) == 0 {
		return found, nil
	}
	query := `SELECT f.id,f.library_id,f.tags,f.status,l.status FROM file_assets f
		JOIN libraries l ON l.id=f.library_id WHERE f.id=ANY($1::varchar[])`
	columns := 5
	if options.artistIndex {
		query = `SELECT f.id,f.library_id,f.tags,f.status,l.status,a."values" FROM file_assets f
			JOIN libraries l ON l.id=f.library_id
			LEFT JOIN artist_indexes a ON a.asset_id=f.id WHERE f.id=ANY($1::varchar[])`
		columns++
	}
	rows, err := tx.Query(ctx, query, ids)
	if err != nil {
		return nil, err
	}
	grants := map[string]bool{}
	for _, id := range actor.Libraries {
		grants[id] = true
	}
	for rows.Next() {
		var item playbackAsset
		var raw, artistRaw []byte
		var fileStatus, libraryStatus string
		fields := [...]any{&item.ID, &item.LibraryID, &raw, &fileStatus, &libraryStatus, &artistRaw}
		if err = rows.Scan(fields[:columns]...); err != nil {
			break
		}
		if !administrator && !grants[item.LibraryID] {
			err = &coreHTTPError{403, "이 세션의 음악에 접근할 권한이 없습니다."}
			break
		}
		item.displayOnly = options.displayQueue && item.ID != options.creditsFor
		if item.displayOnly {
			item.Metadata, err = playbackReadMetadataSubset(raw, playbackQueueDisplayFields[:])
		} else {
			item.Metadata, err = playbackReadAssetMetadata(raw)
		}
		if err != nil {
			break
		}
		if artistRaw != nil {
			var artists map[string]any
			if item.displayOnly {
				artists, err = playbackReadMetadataSubset(artistRaw, playbackArtistFields[:])
			} else {
				artists, err = playbackReadAssetMetadata(artistRaw)
			}
			if err != nil {
				break
			}
			for _, key := range playbackArtistFields {
				if value, exists := artists[key]; exists {
					item.Metadata[key] = value
				}
			}
			if item.ID == options.creditsFor {
				item.Credits, _ = artists["artist_credits"].([]any)
			}
		}
		item.Available = fileStatus == "available" && libraryStatus != "unavailable" && libraryStatus != "not_scanned"
		found[item.ID] = item
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return nil, err
	}
	if len(found) != len(ids) {
		return nil, &coreHTTPError{403, "이 세션의 음악에 접근할 권한이 없습니다."}
	}
	if options.requireAvailable {
		for _, item := range found {
			if !item.Available {
				return nil, &coreHTTPError{409, "재생할 수 없는 곡이 있습니다. 파일 연결을 확인하고 큐를 다시 만드세요."}
			}
		}
	}
	return found, nil
}

func playbackSavedReceipt(ctx context.Context, tx pgx.Tx, sessionID, commandID, digest string) (map[string]any, error) {
	var storedHash string
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT request_hash,result FROM playback_command_receipts WHERE session_id=$1 AND command_id=$2`, sessionID, commandID).Scan(&storedHash, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if storedHash != digest {
		return nil, &coreHTTPError{409, "이미 사용한 명령 ID의 내용이 다릅니다."}
	}
	if !documentJSONUnicode(raw) {
		return nil, errPlaybackSessionUnsupported
	}
	var result map[string]any
	if err = tracksDecode(raw, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func playbackJSONEqual(left, right any) bool {
	a, ae := json.Marshal(left)
	b, be := json.Marshal(right)
	return ae == nil && be == nil && bytes.Equal(a, b)
}

// The guarded update and receipt insert are indivisible. Caller owns commit and
// rollback, including a failed receipt constraint or a competing catalog write.
func playbackCommitCommand(ctx context.Context, tx pgx.Tx, row, state map[string]any, commandID, digest, action string, now time.Time) (map[string]any, error) {
	version := playbackInteger(row["version"])
	queueVersion := playbackInteger(row["queue_version"])
	if !playbackJSONEqual(row["queue"], state["queue"]) {
		queueVersion++
	}
	state["queue_version"], state["version"], state["updated_at"] = queueVersion, version+1, playbackStamp(now)
	if err := playbackWriteState(ctx, tx, row, state, false); err != nil {
		return nil, err
	}
	receipt := map[string]any{"command_id": commandID, "action": action, "applied_version": version + 1}
	if action == "claim_output" {
		receipt["output_generation"] = state["output_generation"]
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO playback_command_receipts(session_id,command_id,request_hash,result,created_at) VALUES($1,$2,$3,$4,$5)`, row["id"], commandID, digest, json.RawMessage(raw), playbackStamp(now))
	return receipt, err
}

// Reports also fence the output generation and sequence; their normal updates
// deliberately leave the command version unchanged. Callers keep any listen
// event or receipt insert in this same transaction.
func playbackWriteState(ctx context.Context, tx pgx.Tx, row, state map[string]any, outputFence bool) error {
	keys := []string{}
	for key, value := range state {
		if !playbackJSONEqual(value, row[key]) {
			if !playbackMutableColumns[key] {
				return errors.New("immutable playback column")
			}
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	args := []any{row["id"], playbackInteger(row["version"])}
	assignments := []string{}
	for _, key := range keys {
		value := state[key]
		if playbackJSONColumns[key] {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			value = json.RawMessage(raw)
		} else if value != nil && playbackIntegerColumns[key] {
			number, err := playbackCounter(value)
			if err != nil || !number.IsInt64() {
				return errPlaybackSessionUnsupported
			}
			value = number.Int64()
		} else if value != nil && playbackFloatColumns[key] {
			number, ok := playbackNumber(value)
			if !ok {
				return errPlaybackSessionUnsupported
			}
			value = number
		}
		args = append(args, value)
		assignments = append(assignments, fmt.Sprintf(`"%s"=$%d`, key, len(args)))
	}
	if len(assignments) == 0 {
		return errors.New("empty playback state update")
	}
	guard := ` WHERE id=$1 AND version=$2`
	if outputFence {
		args = append(args, playbackInteger(row["output_generation"]), playbackInteger(row["report_sequence"]))
		guard += fmt.Sprintf(` AND output_generation=$%d AND report_sequence=$%d`, len(args)-1, len(args))
	}
	changed, err := tx.Exec(ctx, `UPDATE playback_sessions SET `+strings.Join(assignments, ",")+guard, args...)
	if err != nil {
		return err
	}
	if changed.RowsAffected() != 1 {
		if outputFence {
			return &coreHTTPError{409, "세션이 변경됐습니다. 최신 상태를 다시 확인하세요."}
		}
		return &coreHTTPError{409, "다른 Controller가 세션을 변경했습니다. 최신 큐를 확인하세요."}
	}
	return nil
}

// Internal service boundary for the full output-owner migration. It is not
// independently routed while Python still owns output contexts and recovery.
func (s *server) executePlaybackCommand(ctx context.Context, authorization, sessionID string, command playbackCommand, resolve playbackSourceResolver) (playbackMutation, error) {
	var result playbackMutation
	payload := command.Payload
	digest, err := playbackCommandHash(command)
	if err != nil {
		return result, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return result, err
	}
	administrator := actor.Digest == hex.EncodeToString(s.adminDigest[:])
	row, err := playbackOwned(ctx, tx, actor, administrator, sessionID, true)
	if err != nil {
		return result, err
	}
	commandID, ok := payload["command_id"].(string)
	if !ok {
		return result, errors.New("missing command identity")
	}
	saved, err := playbackSavedReceipt(ctx, tx, sessionID, commandID, digest)
	if err != nil {
		return result, err
	}
	if saved != nil {
		if err = tx.Commit(ctx); err != nil {
			return result, err
		}
		return playbackMutation{row, saved, true}, nil
	}
	if !playbackIntegerEqual(payload["expected_version"], row["version"]) {
		return result, &coreHTTPError{409, "다른 Controller가 세션을 변경했습니다. 최신 큐를 확인하세요."}
	}
	now := time.Now()
	queue, _ := playbackQueue(row["queue"])
	action, _ := payload["action"].(string)
	var added []map[string]any
	if action == "replace" || action == "append" || action == "insert_next" {
		source, ok := payload["source"].(map[string]any)
		if !ok || resolve == nil {
			return result, errors.New("missing playback source resolver")
		}
		ids, origin, err := resolve(ctx, tx, actor, administrator, source, now)
		if err != nil {
			return result, err
		}
		added = make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			entryID, err := documentID()
			if err != nil {
				return result, err
			}
			added = append(added, map[string]any{"id": entryID, "asset_id": id, "origin": origin})
		}
		available, err := playbackLoadAssets(ctx, tx, actor, administrator, added, payload["random_start"] != true)
		if err != nil {
			return result, err
		}
		if payload["random_start"] == true {
			playable := make([]map[string]any, 0, len(added))
			for _, entry := range added {
				if available[entry["asset_id"].(string)].Available {
					playable = append(playable, entry)
				}
			}
			origin["skipped_unavailable"] = len(added) - len(playable)
			added = playable
		}
	} else if action == "select" || action == "play" || action == "seek" {
		index := playbackIndex(queue, row["current_entry_id"])
		if action == "select" {
			index = playbackIndex(queue, payload["entry_id"])
		} else if action == "play" && index < 0 && len(queue) > 0 {
			index = 0
		}
		if index >= 0 {
			assets, err := playbackLoadAssets(ctx, tx, actor, administrator, []map[string]any{queue[index]}, action != "seek")
			if err != nil {
				return result, err
			}
			if action == "seek" {
				durationValue := assets[queue[index]["asset_id"].(string)].Metadata["duration"]
				duration, valid := playbackNumber(durationValue)
				// Python isinstance(bool,(int,float)) is true for old tag values.
				if value, ok := durationValue.(bool); ok {
					valid = true
					if value {
						duration = 1
					} else {
						duration = 0
					}
				}
				position, _ := playbackNumber(payload["position"])
				if valid && duration > 0 && position > duration {
					return result, &coreHTTPError{400, "곡 길이 밖으로 이동할 수 없습니다."}
				}
			}
		}
	}
	var entropyErr error
	newID := func() string {
		id, err := documentID()
		if err != nil {
			entropyErr = err
		}
		return id
	}
	shuffle := func(entries []map[string]any) {
		for i := len(entries) - 1; i > 0; i-- {
			at, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
			if err != nil {
				entropyErr = err
				return
			}
			j := int(at.Int64())
			entries[i], entries[j] = entries[j], entries[i]
		}
	}
	state, err := applyPlaybackCommand(row, payload, added, now, newID, shuffle)
	if err != nil {
		return result, err
	}
	if entropyErr != nil {
		return result, entropyErr
	}
	receipt, err := playbackCommitCommand(ctx, tx, row, state, commandID, digest, action, now)
	if err != nil {
		return result, err
	}
	if err = tx.Commit(ctx); err != nil {
		return result, err
	}
	// Refresh after commit, as Python does. A subsequent writer's live version
	// belongs in the response; the receipt keeps this command's applied version.
	read, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return result, err
	}
	defer read.Rollback(ctx)
	actor, err = s.authenticate(ctx, read, authorization)
	if err != nil {
		return result, err
	}
	current, err := playbackOwned(ctx, read, actor, actor.Digest == hex.EncodeToString(s.adminDigest[:]), sessionID, false)
	if err != nil {
		return result, err
	}
	if err = read.Commit(ctx); err != nil {
		return result, err
	}
	return playbackMutation{current, receipt, false}, nil
}
