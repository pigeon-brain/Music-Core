package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var errPlaybackQualityProbeRequired = errors.New("playback quality requires codec header bitrate")

func playbackPreferencesConflict() error {
	return &coreHTTPError{409, "전송 설정이 변경됐습니다. 다시 불러오세요."}
}

func storedPlaybackPreferences(ctx context.Context, tx pgx.Tx, owner, profile string) (int64, playbackQualityPreferences, error) {
	preferences := playbackQualityDefaults()
	var version int64
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT version,preferences FROM stream_preferences WHERE owner_id=$1 AND profile_id=$2`, owner, profile).Scan(&version, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, preferences, nil
	}
	if err != nil {
		return 0, preferences, err
	}
	preferences, err = playbackQualityDecodePreferences(raw)
	return version, preferences, err
}

// The caller supplies the authenticated owner. Empty profiles are permitted
// here because legacy outputs without a context use output_id or ”.
func readPlaybackPreferences(ctx context.Context, tx pgx.Tx, owner, profile string) (map[string]any, error) {
	version, preferences, err := storedPlaybackPreferences(ctx, tx, owner, profile)
	if err != nil {
		return nil, err
	}
	return map[string]any{"version": version, "preferences": playbackQualityPreferencesMap(preferences)}, nil
}

// A fresh token lookup and the guarded write share one transaction. Failed CAS
// attempts never replace the existing owner's preferences or advance a version.
func (s *server) savePlaybackPreferences(ctx context.Context, authorization, profile string, expectedVersion int64, preferences map[string]any) (map[string]any, error) {
	profile, err := playbackUUID(profile)
	if err != nil || expectedVersion < 0 {
		return nil, errors.New("invalid playback preference identity")
	}
	raw, err := json.Marshal(preferences)
	if err != nil {
		return nil, err
	}
	validated, err := playbackQualityDecodePreferences(raw)
	if err != nil {
		return nil, err
	}
	normalized := playbackQualityPreferencesMap(validated)
	raw, err = json.Marshal(normalized)
	if err != nil {
		return nil, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	var version int64
	if expectedVersion == 0 {
		err = tx.QueryRow(ctx, `INSERT INTO stream_preferences(owner_id,profile_id,version,preferences)
			VALUES($1,$2,1,$3) ON CONFLICT(owner_id,profile_id) DO NOTHING RETURNING version`, actor.User, profile, json.RawMessage(raw)).Scan(&version)
	} else {
		// Compare as bigint so a valid but out-of-range expected version simply
		// misses the CAS; it must not overflow while binding the integer column.
		err = tx.QueryRow(ctx, `UPDATE stream_preferences SET version=version+1,preferences=$4
			WHERE owner_id=$1 AND profile_id=$2 AND version::bigint=$3 RETURNING version`, actor.User, profile, expectedVersion, json.RawMessage(raw)).Scan(&version)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, playbackPreferencesConflict()
	}
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	// Python expires its identity map on commit and reads the live preference.
	// A competing writer may already have advanced it; don't return the stale
	// UPDATE result as if it were the current profile.
	read, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer read.Rollback(ctx)
	actor, err = s.authenticate(ctx, read, authorization)
	if err != nil {
		return nil, err
	}
	return readPlaybackPreferences(ctx, read, actor.User, profile)
}

func playbackQualityNormalizedContext(value map[string]any) (map[string]any, *playbackQualityContext, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, nil, err
	}
	normalized, err := parsePlaybackOutputInput("context", raw)
	if err != nil {
		return nil, nil, err
	}
	raw, err = json.Marshal(normalized)
	if err != nil {
		return nil, nil, err
	}
	var contextValue playbackQualityContext
	if err = json.Unmarshal(raw, &contextValue); err != nil {
		return nil, nil, err
	}
	return normalized, &contextValue, nil
}

// This is an internal service boundary: its caller has already authorized the
// session and asset. The shared runtime must belong to the output owner.
func decisionPlaybackQuality(ctx context.Context, tx pgx.Tx, row map[string]any, asset playbackAsset, explicitContext map[string]any, runtime *playbackQualityRuntime, now time.Time) (map[string]any, error) {
	if runtime == nil {
		return nil, errors.New("missing playback quality runtime")
	}
	sessionID, sessionOK := row["id"].(string)
	owner, ownerOK := row["owner_id"].(string)
	playbackID, _ := row["playback_id"].(string)
	if !sessionOK || !ownerOK {
		return nil, errors.New("invalid playback quality session")
	}
	generation := playbackInteger(row["output_generation"])
	if explicitContext != nil {
		normalized, _, err := playbackQualityNormalizedContext(explicitContext)
		if err != nil {
			return nil, err
		}
		// Python remembers a negotiated context before preference/source lookup;
		// a later policy error must not discard this controller's negotiation.
		runtime.remember(sessionID, generation, playbackID, normalized, nil, now)
	}
	remembered := runtime.runtime(sessionID, generation, playbackID, now)
	profile, _ := row["output_id"].(string)
	var contextValue *playbackQualityContext
	if raw, ok := remembered["context"].(map[string]any); ok && len(raw) > 0 {
		normalized, parsed, err := playbackQualityNormalizedContext(raw)
		if err != nil {
			return nil, err
		}
		profile = normalized["profile_id"].(string)
		contextValue = parsed
	}
	_, preferences, err := storedPlaybackPreferences(ctx, tx, owner, profile)
	if err != nil {
		return nil, err
	}
	var size string
	var contentHash *string
	if err = tx.QueryRow(ctx, `SELECT size,content_hash FROM file_assets WHERE id=$1`, asset.ID).Scan(&size, &contentHash); err != nil {
		return nil, err
	}
	codec, _ := asset.Metadata["codec"].(string)
	if contentHash != nil && *contentHash != "" && !tracksTruth(asset.Metadata["bitrate"]) {
		switch strings.ToUpper(codec) {
		case "MP3", "M4A", "MP4", "OGG", "OPUS":
			// Cover bytes can dominate file size. Until the source owner supplies
			// a measured header bitrate, a size estimate would change Python's
			// decision and must not silently select lossy conversion.
			return nil, errPlaybackQualityProbeRequired
		}
	}
	return playbackQualityDecision(playbackQualityAsset{Tags: asset.Metadata, Size: size}, preferences, contextValue, 0)
}
