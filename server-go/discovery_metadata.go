package main

import (
	"context"
	"encoding/json"
	"math/big"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// Discovery evaluates raw hydrated fields, unlike catalog search which uses
// normalized indexes. Read only fields needed by these rules and diversity;
// retain the original value types, null presence and hydration precedence.
func discoveryMetadataPool(ctx context.Context, tx pgx.Tx, actor principal, subset,
	excluded []string, fields map[string]bool, now time.Time) ([]map[string]any, error) {
	pool := []map[string]any{}
	if subset != nil && len(subset) == 0 {
		return pool, nil
	}
	p, err := newTracksPlan(actor, actor.Libraries, tracksQuery{AssetIDs: subset, IncludeUnavailable: false}, now.UTC())
	if err != nil {
		return nil, err
	}
	p.join("index")
	if subset != nil {
		p.filters = append(p.filters, "f.catalog_duplicate=false")
	}
	if len(excluded) > 0 {
		p.filters = append(p.filters, "NOT(rt.recording_id=ANY("+p.bind(excluded)+"::varchar[]))")
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	param := "NULL::text[]"
	if len(keys) > 0 {
		param = p.bind(keys) + "::text[]"
	}
	project := func(column string) string {
		return "coalesce((SELECT jsonb_object_agg(key,value) FROM jsonb_each(" + column + "::jsonb) WHERE key=ANY(" + param + ")),'{}'::jsonb)"
	}
	metadata, own, user, providers := "'{}'::jsonb", "'{}'::jsonb", "'{}'::jsonb", "'[]'::jsonb"
	if len(keys) > 0 {
		p.join("core")
		p.joins = append(p.joins, "LEFT JOIN artist_indexes ai ON ai.asset_id=f.id", "LEFT JOIN user_tags dut ON dut.recording_id=rt.recording_id AND dut.user_id=$2")
		artists := "coalesce((SELECT jsonb_object_agg(key,value) FROM jsonb_each(ai.values::jsonb) WHERE key=ANY(" + param + ") AND key IN ('artist','artist_ids','album_artist','album_artist_ids','composer','composer_ids')),'{}'::jsonb)"
		metadata = "(" + project("f.tags") + "||" + artists + ")"
		own = project("own.values")
		user = "coalesce((SELECT jsonb_object_agg('user.'||key,value) FROM jsonb_each(dut.values::jsonb) WHERE 'user.'||key=ANY(" + param + ")),'{}'::jsonb)"
	}
	needSource := false
	for _, key := range []string{"rating", "favorite", "imported_play_count", "musicbee_play_count", "navidrome_play_count", "imported_last_played", "musicbee_last_played", "navidrome_last_played", "total_play_count", "total_last_played"} {
		needSource = needSource || fields[key]
	}
	if needSource {
		// Keep absent vs explicit null values for the existing provider merger.
		providers = `coalesce((SELECT jsonb_agg(jsonb_build_object('instance',dps.instance,'values',
 coalesce((SELECT jsonb_object_agg(key,value) FROM jsonb_each(dps.values::jsonb)
 WHERE key IN ('rating','favorite','imported_play_count','navidrome_play_count','imported_last_played','navidrome_last_played')),'{}'::jsonb)))
 FROM provider_user_state dps WHERE dps.asset_id=f.id AND dps.user_id=$2),'[]'::jsonb)`
	}
	count, last := "0::bigint", "NULL::text"
	if fields["play_count"] || fields["last_played"] || fields["total_play_count"] || fields["total_last_played"] {
		p.join("history")
		count, last = "coalesce(h.count,0)", "h.last"
	}
	order := " ORDER BY ci.title ASC NULLS LAST,f.id ASC"
	if subset != nil {
		order = " ORDER BY array_position(" + p.bind(subset) + "::varchar[],f.id)"
	}
	rows, err := tx.Query(ctx, p.statement("f.id,rt.recording_id,rt.release_id,"+metadata+","+own+","+user+","+providers+",f.added_at,"+count+","+last, order), p.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, recording, release, added string
		var raw, rawOwn, rawUser, rawProviders json.RawMessage
		var count int64
		var last *string
		if err := rows.Scan(&id, &recording, &release, &raw, &rawOwn, &rawUser, &rawProviders, &added, &count, &last); err != nil {
			return nil, err
		}
		var metadata, preferences, tags map[string]any
		var sources []tracksProvider
		for _, item := range []struct {
			raw    json.RawMessage
			target any
		}{{raw, &metadata}, {rawOwn, &preferences}, {rawUser, &tags}, {rawProviders, &sources}} {
			if err := tracksDecode(item.raw, item.target); err != nil {
				return nil, err
			}
		}
		source, err := tracksMergedProviders(sources)
		if err != nil {
			return nil, err
		}
		for key, value := range source {
			if fields[key] {
				metadata[key] = value
			}
		}
		for key, value := range preferences {
			metadata[key] = value
		}
		if fields["added_at"] {
			metadata["added_at"] = added
		}
		if fields["play_count"] {
			metadata["play_count"] = count
		}
		if fields["last_played"] {
			if last == nil {
				metadata["last_played"] = nil
			} else {
				metadata["last_played"] = *last
			}
		}
		if fields["total_play_count"] {
			total := big.NewInt(count)
			if imported, exists := source["imported_play_count"]; exists {
				n, _ := tracksInteger(imported, false)
				total.Add(total, n)
			}
			metadata["total_play_count"] = json.Number(total.String())
		}
		if fields["total_last_played"] {
			var stamp any
			if last != nil {
				stamp = tracksTimestamp(*last)
			}
			metadata["total_last_played"] = tracksLatest(stamp, source["imported_last_played"])
		}
		for key, value := range tags {
			metadata[key] = value
		}
		pool = append(pool, map[string]any{"track": map[string]any{"id": id, "recording_id": recording, "release_id": release, "metadata": metadata}})
	}
	return pool, rows.Err()
}
