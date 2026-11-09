package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestArtistReviewPostgresHTTP(t *testing.T) {
	ctx, s, other, original := artistEditFixture(t)
	const path = "/api/browse/artists/review"
	const admin = "Bearer synthetic-source-playlist-admin-token"
	get := func(query string) map[string]any {
		return artistEditHTTP(t, s, http.MethodGet, path+query, admin, nil, 200)
	}
	count := func(result map[string]any, total string, size int) []any {
		t.Helper()
		items := result["items"].([]any)
		if result["total"].(json.Number).String() != total || len(items) != size {
			t.Fatalf("unexpected page: %v", result)
		}
		return items
	}
	t.Run("administrator only and validated read-only route", func(t *testing.T) {
		artistEditHTTP(t, s, http.MethodGet, path, "", nil, 401)
		artistEditHTTP(t, s, http.MethodGet, path, "Bearer "+sourcePlaylistTestReader, nil, 403)
		artistEditHTTP(t, s, http.MethodPost, path, admin, nil, 405)
		for _, q := range []string{"?limit=101", "?offset=-1", "?reason=unknown", "?query=%zz"} {
			artistEditHTTP(t, s, http.MethodGet, path+q, admin, nil, 422)
		}
	})
	scanJobsSQL(t, ctx, s.pool, `UPDATE track_artists SET source='artists_tag' WHERE asset_id=$1`, other)
	scanJobsSQL(t, ctx, s.pool, `UPDATE artist_indexes SET override='[]', file_credits='{"evidence":{"source":"synthetic"}}' WHERE asset_id=$1`, other)
	t.Run("counts hints and reads preserve source and index", func(t *testing.T) {
		snapshot := func() string {
			var value string
			err := s.pool.QueryRow(ctx, `SELECT jsonb_build_object(
    'files',(SELECT jsonb_agg(to_jsonb(f) ORDER BY id) FROM file_assets f),
    'indexes',(SELECT jsonb_agg(to_jsonb(i) ORDER BY asset_id) FROM artist_indexes i),
    'artists',(SELECT jsonb_agg(to_jsonb(a) ORDER BY id) FROM artists a),
    'relations',(SELECT jsonb_agg(to_jsonb(t) ORDER BY asset_id,role,position) FROM track_artists t),
    'libraries',(SELECT jsonb_agg(to_jsonb(l) ORDER BY id) FROM libraries l)
   )::text`).Scan(&value)
			if err != nil {
				t.Fatal(err)
			}
			return value
		}
		before := snapshot()
		item := count(get(""), "1", 1)[0].(map[string]any)
		for k, v := range map[string]string{"tracks": "2", "albums": "1", "manual_tracks": "1", "structured_tracks": "1", "evidence_tracks": "1"} {
			if item[k].(json.Number).String() != v {
				t.Fatalf("%s: %v", k, item)
			}
		}
		if item["id"] != original || !reflect.DeepEqual(item["reasons"], []any{"separator"}) {
			t.Fatal(item)
		}
		count(get("?query=SYNTHETIC"), "1", 1)
		count(get("?query="+url.QueryEscape("%")), "0", 0)
		count(get("?query="+url.QueryEscape("_")), "0", 0)
		count(get("?offset=1"), "1", 0)
		count(get("?reason=different_ids"), "0", 0)
		if after := snapshot(); before != after {
			t.Fatal("review changed catalog or source")
		}
	})
	ids := []string{"00000000-0000-4000-8000-000000000151", "00000000-0000-4000-8000-000000000152", "00000000-0000-4000-8000-000000000153"}
	for i, id := range ids {
		scanJobsSQL(t, ctx, s.pool, `INSERT INTO artists(id,name,name_key,musicbrainz_id) VALUES($1,'Synthetic A & Synthetic B','synthetic a & synthetic b',$1)`, id)
		asset, role, position := sourcePlaylistTestAsset, "primary", 1
		if i == 1 {
			asset, role, position = other, "featured", 0
		}
		if i == 2 {
			role, position = "composer", 0
		}
		scanJobsSQL(t, ctx, s.pool, `INSERT INTO track_artists(asset_id,release_track_id,artist_id,role,position,credited_name,name_key,source) VALUES($1,$1,$2,$3,$4,'Synthetic A & Synthetic B','synthetic a & synthetic b','artist_tag')`, asset, id, role, position)
	}
	t.Run("different identities remain distinct and composer is excluded", func(t *testing.T) {
		items := count(get("?reason=different_ids"), "3", 3)
		seen := map[any]bool{}
		for _, v := range items {
			item := v.(map[string]any)
			seen[item["id"]] = true
			if !reflect.DeepEqual(item["reasons"], []any{"separator", "different_ids", "unresolved"}) {
				t.Fatal(item)
			}
		}
		if len(seen) != 3 || seen[ids[2]] {
			t.Fatal(seen)
		}
		first := count(get("?limit=1"), "3", 1)[0].(map[string]any)
		second := count(get("?limit=1&offset=1"), "3", 1)[0].(map[string]any)
		if first["id"] == second["id"] {
			t.Fatal("pagination repeated an artist")
		}
	})
	t.Run("search by alternate name preserves all tracks and same-name evidence", func(t *testing.T) {
		scanJobsSQL(t, ctx, s.pool, `INSERT INTO track_artists(asset_id,release_track_id,artist_id,role,position,credited_name,name_key,source) VALUES($1,$1,$2,'remixer',0,'Unique alternate','unique alternate','artist_tag')`, sourcePlaylistTestAsset, original)
		item := count(get("?reason=different_ids&query=unique+alternate"), "1", 1)[0].(map[string]any)
		if item["id"] != original || item["tracks"].(json.Number).String() != "2" ||
			!reflect.DeepEqual(item["reasons"], []any{"separator", "different_ids", "unresolved"}) {
			t.Fatal(item)
		}
	})
	hidden := "00000000-0000-4000-8000-000000000154"
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report) VALUES($1,'Hidden','hidden:','hidden','complete','{}')`, hidden)
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET library_id=$1 WHERE id=$2`, hidden, other)
	scoped := func(libraries []string, reason string) map[string]any {
		t.Helper()
		tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		result, err := queryArtistReview(ctx, tx, principal{Libraries: libraries}, artistQuery{Limit: 100}, reason)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		var decoded map[string]any
		if err = tracksDecode(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	t.Run("hidden libraries cannot contribute names identities or counts", func(t *testing.T) {
		count(scoped([]string{}, ""), "0", 0)
		count(scoped([]string{sourcePlaylistTestLibrary}, "different_ids"), "0", 0)
		items := count(scoped([]string{sourcePlaylistTestLibrary}, ""), "2", 2)
		for _, v := range items {
			item := v.(map[string]any)
			if item["tracks"].(json.Number).String() != "1" || item["manual_tracks"].(json.Number).String() != "0" {
				t.Fatal(item)
			}
		}
		count(scoped([]string{sourcePlaylistTestLibrary, hidden}, "different_ids"), "3", 3)
	})
	t.Run("missing duplicate and unavailable music cannot contribute evidence", func(t *testing.T) {
		scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET catalog_duplicate=true WHERE id=$1`, other)
		count(get("?reason=different_ids"), "0", 0)
		scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET catalog_duplicate=false,status='missing' WHERE id=$1`, other)
		count(get("?reason=different_ids"), "0", 0)
		scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET status='available' WHERE id=$1`, other)
		scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET status='unavailable' WHERE id=$1`, hidden)
		count(get("?reason=different_ids"), "0", 0)
	})
}
