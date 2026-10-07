package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (s *server) prepareAlbumProjection(ctx context.Context, auth string) (map[string]any, error) {
	for attempt := 0; attempt < 3; attempt++ {
		result, err := s.publishAlbumProjection(ctx, auth)
		var conflict *pgconn.PgError
		if errors.As(err, &conflict) && (conflict.Code == "40001" || conflict.Code == "40P01") && attempt < 2 {
			continue
		}
		if err != nil {
			return nil, err
		}
		value := map[string]any{"scope_id": result.ScopeID, "rebuilt": result.Rebuilt}
		if result.Rebuilt {
			value["count"] = result.Count
		}
		return value, nil
	}
	return nil, errors.New("album projection retry exhausted")
}

func (s *server) publishAlbumProjection(ctx context.Context, auth string) (result projectionPreparation, err error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return result, err
	}
	result, err = prepareProjection(ctx, tx, actor.Libraries)
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

// Reuse the existing permission-scope projection. Only distinct facet values
// enter Go; this avoids hydrating a million album payloads and user aggregates.
func readAlbumFacets(ctx context.Context, tx pgx.Tx, actor principal) (json.RawMessage, bool, error) {
	key := scopeID(actor.Libraries)
	ready, err := projectionReady(ctx, tx, key, actor.Libraries)
	if err != nil || !ready {
		return nil, ready, err
	}
	var value json.RawMessage
	err = tx.QueryRow(ctx, `WITH scoped AS MATERIALIZED (
 SELECT payload FROM album_projection_items WHERE scope_id=$1
), genre_values AS (SELECT DISTINCT jsonb_array_elements_text(payload->'genres') AS value FROM scoped),
format_values AS (SELECT DISTINCT jsonb_array_elements_text(payload->'formats') AS value FROM scoped),
year_values AS (SELECT DISTINCT (payload->>'year')::int AS value FROM scoped WHERE payload->>'year' ~ '^[0-9]+$'),
artist_values AS (SELECT DISTINCT a.id,a.name FROM artists a JOIN track_artists ta ON ta.artist_id=a.id
 JOIN file_assets f ON f.id=ta.asset_id WHERE f.library_id=ANY($2::varchar[]) AND f.status='available')
SELECT jsonb_build_object(
 'artists',coalesce((SELECT jsonb_agg(jsonb_build_object('id',id,'name',name) ORDER BY name,id) FROM artist_values),'[]'::jsonb),
 'genres',coalesce((SELECT jsonb_agg(value) FROM genre_values),'[]'::jsonb),
 'years',coalesce((SELECT jsonb_agg(value ORDER BY value DESC) FROM year_values),'[]'::jsonb),
 'formats',coalesce((SELECT jsonb_agg(value COLLATE "C" ORDER BY value COLLATE "C") FROM format_values),'[]'::jsonb),
 'libraries',coalesce((SELECT jsonb_agg(jsonb_build_object('id',id,'name',name) ORDER BY name) FROM libraries WHERE id=ANY($2::varchar[])),'[]'::jsonb))`, key, actor.Libraries).Scan(&value)
	if err != nil {
		return nil, true, err
	}
	var result map[string]json.RawMessage
	if err = json.Unmarshal(value, &result); err != nil {
		return nil, true, err
	}
	var genres []string
	if err = json.Unmarshal(result["genres"], &genres); err != nil {
		return nil, true, err
	}
	sort.Slice(genres, func(i, j int) bool {
		a, b := normalized(genres[i]), normalized(genres[j])
		if a == b {
			return genres[i] < genres[j]
		}
		return a < b
	})
	result["genres"], err = json.Marshal(genres)
	if err != nil {
		return nil, true, err
	}
	value, err = json.Marshal(result)
	return value, true, err
}

func (s *server) albumFacets(ctx context.Context, auth string) (json.RawMessage, error) {
	for attempt := 0; attempt < 3; attempt++ {
		tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			return nil, err
		}
		actor, err := s.authenticate(ctx, tx, auth)
		var result json.RawMessage
		var ready bool
		if err == nil {
			result, ready, err = readAlbumFacets(ctx, tx, actor)
		}
		if err == nil {
			err = tx.Commit(ctx)
		} else {
			_ = tx.Rollback(ctx)
		}
		if err != nil || ready {
			return result, err
		}
		if err = s.ensureProjection(ctx, auth); err != nil {
			return nil, err
		}
	}
	return nil, &coreHTTPError{409, "앨범 색인이 변경됐습니다. 다시 조회하세요."}
}

func (s *server) serveAlbumFacets(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/api/browse/album-facets" && r.URL.Path != "/api/browse/album-projection" {
		return false
	}
	method := http.MethodGet
	if r.URL.Path == "/api/browse/album-projection" {
		method = http.MethodPost
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		detail(w, 405, "Method Not Allowed")
		return true
	}
	ctx, stop := context.WithTimeout(r.Context(), 50*time.Second)
	defer stop()
	var value any
	var err error
	if method == http.MethodPost {
		value, err = s.prepareAlbumProjection(ctx, r.Header.Get("Authorization"))
	} else {
		value, err = s.albumFacets(ctx, r.Header.Get("Authorization"))
	}
	if err != nil {
		writeCoreFailure(w, r, err, "앨범 필터·색인을 처리하지 못했습니다.")
	} else {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		writePlaybackJSONStatus(w, r, 200, value)
	}
	return true
}
