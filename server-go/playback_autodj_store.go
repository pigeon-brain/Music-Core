package main

import (
	"context"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Keep policy checks ahead of the recipe lookup/decoding. A broken or missing
// recipe must not replace Python's earlier version/repeat/empty-queue errors.
func playbackAutoDJStorePreflight(row, body map[string]any) error {
	if !playbackIntegerEqual(row["version"], body["expected_version"]) {
		return &coreHTTPError{409, "재생 큐가 변경됐습니다. 다시 확인하세요."}
	}
	if !tracksTruth(body["enabled"]) {
		return nil
	}
	if row["repeat_mode"] != "off" || tracksTruth(row["shuffled"]) {
		return &coreHTTPError{409, "AutoDJ를 켜려면 반복과 셔플을 끄세요."}
	}
	queue, err := playbackQueue(row["queue"])
	if err != nil {
		return err
	}
	if len(queue) == 0 {
		return &coreHTTPError{409, "먼저 곡이나 믹스를 재생하세요."}
	}
	if playbackInteger(body["low_water"]) >= playbackInteger(body["target"]) {
		return &coreHTTPError{422, "채우기 기준은 유지할 곡 수보다 작아야 합니다."}
	}
	return nil
}

// Transactional storage boundary; caller authenticates, commits or rolls back,
// and refreshes the response. It never runs preview, a scheduler, or backoff.
func configurePlaybackAutoDJTx(ctx context.Context, tx pgx.Tx, actor principal, administrator bool, sessionID string, body map[string]any, now time.Time) (playbackMutation, error) {
	var result playbackMutation
	row, err := playbackOwned(ctx, tx, actor, administrator, sessionID, true)
	if err != nil {
		return result, err
	}
	commandID, ok := body["command_id"].(string)
	if !ok || commandID == "" {
		return result, errPlaybackSessionUnsupported
	}
	requestHash, err := playbackAutoDJIdentityHash(body)
	if err != nil {
		return result, err
	}
	receipt, err := playbackSavedReceipt(ctx, tx, sessionID, commandID, requestHash)
	if err != nil {
		return result, err
	}
	if receipt != nil {
		return playbackMutation{row, receipt, true}, nil
	}
	if err = playbackAutoDJStorePreflight(row, body); err != nil {
		return result, err
	}
	var recipe *playbackAutoDJRecipe
	if tracksTruth(body["enabled"]) && body["recipe_id"] != nil {
		stored, err := scanMixRecipe(tx.QueryRow(ctx, mixRecipeSelect, body["recipe_id"]))
		if err != nil {
			return result, err
		}
		if stored == nil || stored.Owner != actor.User {
			return result, &coreHTTPError{404, "저장한 믹스를 선택하세요."}
		}
		var config map[string]any
		if !documentJSONUnicode(stored.Recipe) || tracksDecode(stored.Recipe, &config) != nil || config == nil {
			return result, errPlaybackSessionUnsupported
		}
		recipe = &playbackAutoDJRecipe{ID: stored.ID, Owner: stored.Owner, Name: stored.Name, Version: stored.Version, Config: config}
	}
	state, references, err := playbackAutoDJConfigureState(row, body, recipe, actor.User, actor.Digest, now)
	if err != nil {
		return result, err
	}
	if references != nil {
		// authenticate supplies every library for an administrator. References
		// check playlist ownership and seed access, not physical availability.
		if err = checkMixRecipeReferences(ctx, tx, actor, references); err != nil {
			return result, err
		}
	}
	receipt, err = playbackCommitCommand(ctx, tx, row, state, commandID, requestHash, "autodj", now)
	if err != nil {
		return result, err
	}
	return playbackMutation{state, receipt, false}, nil
}

func (s *server) executePlaybackAutoDJConfigure(ctx context.Context, authorization, sessionID string, body map[string]any) (playbackMutation, error) {
	var result playbackMutation
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return result, err
	}
	result, err = configurePlaybackAutoDJTx(ctx, tx, actor, actor.Digest == hex.EncodeToString(s.adminDigest[:]), sessionID, body, time.Now())
	if err != nil {
		return playbackMutation{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return playbackMutation{}, err
	}
	if s.playback != nil && s.playback.autodj != nil {
		s.playback.autodj.reset(sessionID)
	}
	// The receipt keeps its applied version while replays return the live row.
	result.Row, err = s.playbackRefresh(ctx, authorization, sessionID)
	if err != nil {
		return playbackMutation{}, err
	}
	if result.Row == nil {
		return playbackMutation{}, errors.New("missing configured playback session")
	}
	return result, nil
}
