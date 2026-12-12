package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	autoDJAdditionHistoryLimit = 100
	autoDJRepeatExclusionLimit = 1000
)

type playbackAutoDJAddition struct {
	EntryID string `json:"entry_id"`
	AssetID string `json:"asset_id"`
	Method  string `json:"method"`
	AddedAt string `json:"added_at"`
}

type playbackAutoDJHistory struct {
	Entries              []playbackAutoDJAddition `json:"entries"`
	HistoryLimit         int                      `json:"history_limit"`
	RepeatExclusionLimit int                      `json:"repeat_exclusion_limit"`
}

func recentAutoDJValues(config map[string]any, key string, limit int) []any {
	values, _ := config[key].([]any)
	limit = min(len(values), limit)
	return values[len(values)-limit:]
}

func autoDJExcludedRecordings(config map[string]any, limit int) []string {
	recordings := recentAutoDJValues(config, "recent_addition_recordings", min(max(0, limit), autoDJRepeatExclusionLimit))
	ids := make([]string, 0, len(recordings))
	for _, value := range recordings {
		if id, ok := value.(string); ok && id != "" && len(id) <= 36 {
			ids = append(ids, id)
		}
	}
	return ids
}

func autoDJAdditionMethod(method string) bool {
	switch method {
	case "sonic", "metadata", "library", "playlist":
		return true
	default:
		return false
	}
}

func parseAutoDJAddition(value any) (playbackAutoDJAddition, bool) {
	entry, ok := value.(map[string]any)
	if !ok {
		return playbackAutoDJAddition{}, false
	}
	text := func(key string) string {
		value, _ := entry[key].(string)
		return value
	}
	result := playbackAutoDJAddition{
		EntryID: text("entry_id"), AssetID: text("asset_id"), Method: text("method"), AddedAt: text("added_at"),
	}
	_, err := time.Parse(time.RFC3339Nano, result.AddedAt)
	return result, err == nil && autoDJAdditionMethod(result.Method) &&
		result.EntryID != "" && len(result.EntryID) <= 36 && result.AssetID != "" && len(result.AssetID) <= 36
}

// The refill's version/lease-guarded update writes these entries and the queue
// together. Each row describes an occurrence, while repeats use recording IDs
// so a different file of the same recording cannot reappear after removal.
func recordAutoDJAdditions(state map[string]any, items []any, now time.Time) error {
	config, _ := state["auto_dj"].(map[string]any)
	queue, err := playbackQueue(state["queue"])
	if err != nil || config == nil || len(items) > len(queue) {
		return errPlaybackSessionUnsupported
	}
	history := append([]any{}, recentAutoDJValues(config, "addition_history", autoDJAdditionHistoryLimit)...)
	recordings := append([]any{}, recentAutoDJValues(config, "recent_addition_recordings", autoDJRepeatExclusionLimit)...)
	for i, entry := range queue[len(queue)-len(items):] {
		item, _ := items[i].(map[string]any)
		track, _ := item["track"].(map[string]any)
		recording, _ := track["recording_id"].(string)
		method, _ := item["method"].(string)
		if recording == "" || len(recording) > 36 || !autoDJAdditionMethod(method) || entry["asset_id"] != track["id"] {
			return errPlaybackSessionUnsupported
		}
		history = append(history, map[string]any{
			"entry_id": entry["id"], "asset_id": entry["asset_id"], "method": method, "added_at": playbackStamp(now),
		})
		recordings = append(recordings, recording)
	}
	config["addition_history"] = history[max(0, len(history)-autoDJAdditionHistoryLimit):]
	config["recent_addition_recordings"] = recordings[max(0, len(recordings)-autoDJRepeatExclusionLimit):]
	return nil
}

func (s *server) playbackAutoDJHistory(ctx context.Context, authorization, sessionID string) (playbackAutoDJHistory, error) {
	result := playbackAutoDJHistory{
		Entries: []playbackAutoDJAddition{}, HistoryLimit: autoDJAdditionHistoryLimit, RepeatExclusionLimit: autoDJRepeatExclusionLimit,
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, authorization)
	if err != nil {
		return result, err
	}
	row, err := playbackReadOwned(ctx, tx, actor, sessionID, false)
	if err != nil {
		return result, err
	}
	config, _ := row["auto_dj"].(map[string]any)
	values := recentAutoDJValues(config, "addition_history", autoDJAdditionHistoryLimit)
	ids := make([]string, 0, len(values))
	candidates := make([]playbackAutoDJAddition, 0, len(values))
	for i := len(values) - 1; i >= 0; i-- {
		if entry, valid := parseAutoDJAddition(values[i]); valid {
			ids = append(ids, entry.AssetID)
			candidates = append(candidates, entry)
		}
	}
	if len(ids) == 0 {
		return result, tx.Commit(ctx)
	}
	rows, err := tx.Query(ctx, `SELECT f.id FROM file_assets f JOIN libraries l ON l.id=f.library_id
 WHERE f.id=ANY($1::varchar[]) AND f.library_id=ANY($2::varchar[])
 AND f.status='available' AND l.status NOT IN ('unavailable','not_scanned')`, ids, actor.Libraries)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	visible := make(map[string]bool, len(ids))
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return result, err
		}
		visible[id] = true
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	for _, entry := range candidates {
		if visible[entry.AssetID] {
			result.Entries = append(result.Entries, entry)
		}
	}
	return result, tx.Commit(ctx)
}
