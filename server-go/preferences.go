package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func preferenceMissing(album bool) error {
	if album {
		return &coreHTTPError{404, "앨범을 찾을 수 없습니다."}
	}
	return &coreHTTPError{404, "곡을 찾을 수 없습니다."}
}

func preferenceConflict(album, concurrent bool) error {
	message := "좋아요·별점이 변경됐습니다. 최신 값을 불러오세요."
	if album {
		message = "앨범의 좋아요·별점이 변경됐습니다. 최신 값을 불러오세요."
	}
	if concurrent {
		message = "다른 화면에서 좋아요·별점이 변경됐습니다."
		if album {
			message = "다른 화면에서 앨범 평가가 변경됐습니다."
		}
	}
	return &coreHTTPError{409, message}
}

func preferenceTarget(ctx context.Context, tx pgx.Tx, actor principal, id string, album bool) (string, error) {
	if !album {
		return accessibleRecording(ctx, tx, actor, id)
	}
	seen := map[string]bool{}
	for {
		if seen[id] {
			return "", errTracksReleaseCycle
		}
		seen[id] = true
		var target string
		err := tx.QueryRow(ctx, `SELECT target_id FROM release_redirects WHERE source_id=$1`, id).Scan(&target)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return "", err
		}
		id = target
	}
	var found bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM release_tracks rt
 JOIN file_assets f ON f.release_track_id=rt.id JOIN libraries l ON l.id=f.library_id
 WHERE rt.release_id=$1 AND f.library_id=ANY($2::varchar[]) AND f.status='available'
 AND l.status NOT IN ('unavailable','not_scanned'))`, id, actor.Libraries).Scan(&found)
	if err != nil {
		return "", err
	}
	if !found {
		return "", preferenceMissing(true)
	}
	return id, nil
}

func preferenceOwn(ctx context.Context, tx pgx.Tx, user, id string, album bool) (map[string]any, int64, error) {
	table, column := preferenceTable(album)
	var raw []byte
	var version int64
	err := tx.QueryRow(ctx, `SELECT "values",version FROM `+table+` WHERE user_id=$1 AND `+column+`=$2`, user, id).Scan(&raw, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return map[string]any{}, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	var own map[string]any
	if err = tracksDecode(raw, &own); err != nil || own == nil {
		return nil, 0, errors.New("invalid preference state")
	}
	return own, version, nil
}

func preferenceTable(album bool) (string, string) {
	if album {
		return "album_user_state", "release_id"
	}
	return "core_user_state", "recording_id"
}

func preferenceData(ctx context.Context, tx pgx.Tx, actor principal, asset, target string, album bool) (map[string]any, error) {
	own, version, err := preferenceOwn(ctx, tx, actor.User, target, album)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"version": version, "favorite": false, "rating": json.Number("0")}
	if album {
		// Read the same per-recording/imported aggregation as the browse endpoint.
		query := `WITH stats_targets AS (SELECT $1::varchar AS release_id), ` + albumStatsSQL + `
 SELECT coalesce(favorite,false),coalesce(rating,0) FROM stats`
		var favorite bool
		var rating float64
		err = tx.QueryRow(ctx, query, target, actor.Libraries, actor.User).Scan(&favorite, &rating)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			result["favorite"], result["rating"] = favorite, rating
		}
		for _, key := range []string{"favorite", "rating"} {
			if value, exists := own[key]; exists {
				result[key] = value
			}
		}
		return result, nil
	}
	rows, err := tx.Query(ctx, `SELECT instance,"values" FROM provider_user_state WHERE user_id=$1 AND asset_id=$2`, actor.User, asset)
	if err != nil {
		return nil, err
	}
	providers := []tracksProvider{}
	for rows.Next() {
		var item tracksProvider
		var raw []byte
		if err = rows.Scan(&item.Instance, &raw); err == nil {
			err = tracksDecode(raw, &item.Values)
		}
		if err != nil {
			rows.Close()
			return nil, err
		}
		providers = append(providers, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	merged, err := tracksMergedProviders(providers)
	if err != nil {
		return nil, err
	}
	for key, value := range own {
		merged[key] = value
	}
	result["overrides"] = own
	result["favorite"] = tracksTruth(merged["favorite"])
	if value, exists := merged["rating"]; exists {
		result["rating"] = value
	}
	return result, nil
}

func preferenceReceipt(ctx context.Context, tx pgx.Tx, user string, input preferenceInput, digest string) (json.RawMessage, error) {
	if input.Operation == "" {
		return nil, nil
	}
	var hash string
	var result json.RawMessage
	err := tx.QueryRow(ctx, `SELECT request_hash,result FROM preference_receipts WHERE user_id=$1 AND operation_id=$2`, user, input.Operation).Scan(&hash, &result)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if hash != digest {
		return nil, &coreHTTPError{409, "같은 오프라인 변경 ID의 내용이 다릅니다."}
	}
	return result, nil
}

func (s *server) readPreference(ctx context.Context, auth, id string, album bool) (json.RawMessage, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	target, err := preferenceTarget(ctx, tx, actor, id, album)
	if err != nil {
		return nil, err
	}
	result, err := preferenceData(ctx, tx, actor, id, target, album)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(result)
	if err == nil {
		err = tx.Commit(ctx)
	}
	return raw, err
}

func (s *server) writePreference(ctx context.Context, auth, id string, album bool, input preferenceInput) (json.RawMessage, error) {
	// Read committed + guarded UPDATE/INSERT preserves the Python CAS contract.
	// A failed receipt insertion rolls back the preference update as one unit.
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	if album {
		// Local album reconciliation holds this library FOR UPDATE through its
		// redirect/state publication. Lock before resolving the requested release
		// so a waiting writer sees the newly committed canonical target. Redirect
		// source releases are retained and stay in the same library.
		var library string
		err = tx.QueryRow(ctx, `SELECT l.id FROM libraries l JOIN releases r ON r.library_id=l.id
 WHERE r.id=$1 AND l.id=ANY($2::varchar[]) FOR SHARE OF l`, id, actor.Libraries).Scan(&library)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, preferenceMissing(true)
		}
		if err != nil {
			return nil, err
		}
	}
	target, err := preferenceTarget(ctx, tx, actor, id, album)
	if err != nil {
		return nil, err
	}
	digest := input.hash(id)
	if !album {
		if saved, err := preferenceReceipt(ctx, tx, actor.User, input, digest); err != nil || saved != nil {
			return saved, err
		}
	}
	own, version, err := preferenceOwn(ctx, tx, actor.User, target, album)
	if err != nil {
		return nil, err
	}
	recoverReceipt := func(conflict error) (json.RawMessage, error) {
		_ = tx.Rollback(ctx)
		if album || input.Operation == "" {
			return nil, conflict
		}
		// Use a new snapshot after a competing writer commits its receipt. Recheck
		// access before replay so revoked credentials cannot read a saved result.
		retry, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadOnly})
		if err != nil {
			return nil, err
		}
		defer retry.Rollback(ctx)
		fresh, err := s.authenticate(ctx, retry, auth)
		if err != nil {
			return nil, err
		}
		if _, err = preferenceTarget(ctx, retry, fresh, id, false); err != nil {
			return nil, err
		}
		result, err := preferenceReceipt(ctx, retry, fresh.User, input, digest)
		if err != nil || result != nil {
			return result, err
		}
		return nil, conflict
	}
	if version != input.Version {
		return recoverReceipt(preferenceConflict(album, false))
	}
	input.apply(own)
	raw, err := json.Marshal(own)
	if err != nil {
		return nil, err
	}
	table, column := preferenceTable(album)
	var changed pgconn.CommandTag
	if version == 0 {
		changed, err = tx.Exec(ctx, `INSERT INTO `+table+` (user_id,`+column+`,"values",version)
 VALUES ($1,$2,$3,1) ON CONFLICT (user_id,`+column+`) DO UPDATE
 SET "values"=excluded."values",version=`+table+`.version+1 WHERE `+table+`.version=0`, actor.User, target, raw)
	} else {
		changed, err = tx.Exec(ctx, `UPDATE `+table+` SET "values"=$3,version=version+1
 WHERE user_id=$1 AND `+column+`=$2 AND version=$4`, actor.User, target, raw, input.Version)
	}
	if err != nil {
		return nil, err
	}
	if changed.RowsAffected() != 1 {
		return recoverReceipt(preferenceConflict(album, true))
	}
	if album {
		// Album writes have no offline receipt. Like Python, compute the response
		// once, from the fresh post-commit snapshot rather than aggregating twice.
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
		return s.readPreference(ctx, auth, id, true)
	}
	result, err := preferenceData(ctx, tx, actor, id, target, album)
	if err != nil {
		return nil, err
	}
	raw, err = json.Marshal(result)
	if err != nil {
		return nil, err
	}
	if !album && input.Operation != "" {
		_, err = tx.Exec(ctx, `INSERT INTO preference_receipts (user_id,operation_id,request_hash,result,created_at)
 VALUES ($1,$2,$3,$4,$5)`, actor.User, input.Operation, digest, raw, time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00"))
		if err != nil {
			var constraint *pgconn.PgError
			if errors.As(err, &constraint) && constraint.Code == "23505" {
				return recoverReceipt(preferenceConflict(false, true))
			}
			return nil, fmt.Errorf("preference receipt: %w", err)
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return raw, nil
}
