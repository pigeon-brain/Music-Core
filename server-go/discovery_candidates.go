package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// A nil subset selects the library; an empty non-nil subset selects nothing.
// Subsets retain their first occurrence order (playlist or ranked sonic IDs).
// Callers authenticate and validate references in this same transaction. This
// helper does not authorize arbitrary playlist/seed references on its own.
func discoveryCandidatePool(ctx context.Context, tx pgx.Tx, actor principal, rule *tracksRule,
	subset, excludedRecordings []string, artists bool, now time.Time) ([]map[string]any, error) {
	pool := []map[string]any{}
	if subset != nil && len(subset) == 0 {
		return pool, nil
	}
	q := tracksQuery{SortBy: "title", IncludeUnavailable: false, AssetIDs: subset, Rule: rule}
	p, err := newTracksPlan(actor, actor.Libraries, q, now.UTC())
	if err != nil {
		return nil, err
	}
	// Discovery.by_id comes from the ordinary available catalog, which omits
	// duplicates and missing title-index rows even for playlist/sonic sources.
	p.join("index")
	if subset != nil {
		p.filters = append(p.filters, "f.catalog_duplicate=false")
	}
	if len(excludedRecordings) > 0 {
		p.filters = append(p.filters, "NOT(rt.recording_id=ANY("+p.bind(excludedRecordings)+"::varchar[]))")
	}
	metadata := "'{}'::jsonb"
	if artists {
		p.join("core")
		p.joins = append(p.joins, "LEFT JOIN artist_indexes ai ON ai.asset_id=f.id")
		// Preserve key presence: an explicit null in an override removes the raw
		// artist value. Core values have the same final precedence as hydration.
		metadata = `jsonb_build_object(
 'artist',CASE WHEN own.values::jsonb ? 'artist' THEN own.values::jsonb->'artist'
 WHEN ai.values::jsonb ? 'artist' THEN ai.values::jsonb->'artist' ELSE f.tags::jsonb->'artist' END,
 'artist_ids',CASE WHEN own.values::jsonb ? 'artist_ids' THEN own.values::jsonb->'artist_ids'
 WHEN ai.values::jsonb ? 'artist_ids' THEN ai.values::jsonb->'artist_ids' ELSE f.tags::jsonb->'artist_ids' END)`
	}
	order := " ORDER BY ci.title ASC NULLS LAST,f.id ASC"
	if subset != nil {
		order = " ORDER BY array_position(" + p.bind(subset) + "::varchar[],f.id)"
	}
	rows, err := tx.Query(ctx, p.statement("f.id,rt.recording_id,rt.release_id,"+metadata, order), p.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, recording, release string
		var raw json.RawMessage
		if err := rows.Scan(&id, &recording, &release, &raw); err != nil {
			return nil, err
		}
		var metadata map[string]any
		if err := tracksDecode(raw, &metadata); err != nil {
			return nil, err
		}
		pool = append(pool, map[string]any{"track": map[string]any{
			"id": id, "recording_id": recording, "release_id": release, "metadata": metadata,
		}})
	}
	return pool, rows.Err()
}

// Expand only the selected items while preserving candidate reason/similarity
// and source counts. Selection and hydration use one authorized DB snapshot.
func hydrateDiscoverySelection(ctx context.Context, tx pgx.Tx, user string, result map[string]any) error {
	items, ok := result["items"].([]map[string]any)
	if !ok {
		return errors.New("invalid discovery selection")
	}
	if len(items) == 0 {
		return nil
	}
	ids := make([]string, len(items))
	for i, item := range items {
		track, ok := item["track"].(map[string]any)
		if !ok {
			return errors.New("invalid discovery selected track")
		}
		ids[i], ok = track["id"].(string)
		if !ok {
			return errors.New("invalid discovery selected ID")
		}
	}
	tracks, err := hydrateTracks(ctx, tx, user, ids)
	if err != nil {
		return err
	}
	if len(tracks) != len(items) {
		return errors.New("discovery selection changed within snapshot")
	}
	for i, track := range tracks {
		if track.ID != ids[i] || !track.Available {
			return errors.New("discovery selection unavailable within snapshot")
		}
	}
	for i, track := range tracks {
		items[i]["track"] = track
	}
	return nil
}
