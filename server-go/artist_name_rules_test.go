package main

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
)

func TestArtistNameRulesPostgresHTTP(t *testing.T) {
	ctx, s, other, _ := artistEditFixture(t)
	const admin = "Bearer synthetic-source-playlist-admin-token"
	const otherLibrary = "00000000-0000-4000-8000-000000000154"
	const name = "Synthetic A; Synthetic B"
	const asset = sourcePlaylistTestAsset
	split := []string{"Synthetic A", "Synthetic B"}

	scanJobsSQL(t, ctx, s.pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
 VALUES($1,'Other','other:','other','complete','{}')`, otherLibrary)
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET library_id=$1 WHERE id=$2`, otherLibrary, other)
	tags := map[string]any{"title": "Synthetic track", "artist": []any{name}, "album": "Synthetic"}
	raw := map[string]any{"ARTIST": []any{name}}
	for _, target := range []struct{ id, library string }{{asset, sourcePlaylistTestLibrary}, {other, otherLibrary}} {
		scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET tags=$1,raw_tags=$2 WHERE id=$3`, tags, raw, target.id)
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err = scanIndexArtists(ctx, tx, target.id, target.library, tags, raw); err != nil {
			t.Fatal(err)
		}
		if err = scanRefreshCatalog(ctx, tx, target.id, tags); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	names := func(id string) []string {
		t.Helper()
		var values []string
		err := s.pool.QueryRow(ctx, `SELECT array_agg(credited_name ORDER BY position)
 FROM track_artists WHERE asset_id=$1 AND role='primary'`, id).Scan(&values)
		if err != nil {
			t.Fatal(err)
		}
		return values
	}
	wantNames := func(id string, want []string) {
		t.Helper()
		if got := names(id); !reflect.DeepEqual(got, want) {
			t.Fatalf("expected credits %v, got %v", want, got)
		}
	}
	path := "/api/libraries/" + sourcePlaylistTestLibrary + "/artist-rules"
	edit := "/api/assets/" + asset + "/artists"
	body := map[string]any{"literal_names": []string{"Ｓynthetic A; Synthetic B"}, "expected_version": 0}
	artistEditHTTP(t, s, http.MethodGet, path, "", nil, 401)
	artistEditHTTP(t, s, http.MethodPost, path+"/preview", "Bearer "+sourcePlaylistTestReader, body, 403)
	artistEditHTTP(t, s, http.MethodPut, path, admin, body, 422)
	preview := artistEditHTTP(t, s, http.MethodPost, path+"/preview", admin, body, 200)
	if preview["total"].(json.Number).String() != "1" || len(preview["items"].([]any)) != 1 {
		t.Fatal(preview)
	}
	track := preview["items"].([]any)[0].(map[string]any)
	if track["id"] != asset || len(track["before"].([]any)) != 2 || track["after"].([]any)[0].(map[string]any)["name"] != name {
		t.Fatal(track)
	}
	wantNames(asset, split)
	body["preview_revision"] = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	artistEditHTTP(t, s, http.MethodPut, path, admin, body, 409)
	wantNames(asset, split)
	body["preview_revision"] = preview["preview_revision"]
	applied := artistEditHTTP(t, s, http.MethodPut, path, admin, body, 200)
	if applied["version"].(json.Number).String() != "1" || applied["changed"].(json.Number).String() != "1" {
		t.Fatal(applied)
	}
	wantNames(asset, []string{name})
	wantNames(other, split)
	artistEditHTTP(t, s, http.MethodPut, path, admin, body, 409)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	policy, err := readArtistNamePolicy(ctx, tx, sourcePlaylistTestLibrary)
	if err != nil {
		t.Fatal(err)
	}
	// Refresh the index from changed file metadata, then run normal reconciliation.
	tags["title"] = "Updated synthetic title"
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET tags=$1 WHERE id=$2`, tags, asset)
	if err = scanIndexArtists(ctx, tx, asset, sourcePlaylistTestLibrary, tags, raw, policy); err != nil {
		t.Fatal(err)
	}
	if _, err = scanReconcileArtists(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wantNames(asset, []string{name})
	wantNames(other, split)

	current := artistEditHTTP(t, s, http.MethodGet, edit, admin, nil, 200)
	manual := artistEditHTTP(t, s, http.MethodPut, edit, admin,
		map[string]any{"expected_version": current["version"], "credits": []map[string]any{{"name": "Manual choice", "role": "primary"}}}, 200)
	body = map[string]any{"literal_names": []string{}, "expected_version": 1}
	preview = artistEditHTTP(t, s, http.MethodPost, path+"/preview", admin, body, 200)
	if preview["total"].(json.Number).String() != "0" {
		t.Fatal(preview)
	}
	body["preview_revision"] = preview["preview_revision"]
	artistEditHTTP(t, s, http.MethodPut, path, admin, body, 200)
	wantNames(asset, []string{"Manual choice"})
	artistEditHTTP(t, s, http.MethodPut, edit, admin, map[string]any{"expected_version": manual["version"], "credits": nil}, 200)
	wantNames(asset, split)

	var untouched bool
	if err = s.pool.QueryRow(ctx, `SELECT raw_tags::jsonb=$1::jsonb FROM file_assets WHERE id=$2`, raw, asset).Scan(&untouched); err != nil || !untouched {
		t.Fatalf("raw tags changed: %v %v", untouched, err)
	}
}

func TestArtistNameRulePreservesExplicitMusicBrainzAlignment(t *testing.T) {
	name := "Synthetic A; Synthetic B"
	ids := []any{"00000000-0000-4000-8000-000000000151", "00000000-0000-4000-8000-000000000152"}
	policy, err := newArtistNamePolicy([]string{name}, 1)
	if err != nil {
		t.Fatal(err)
	}
	row, _, err := scanBuildArtistIndex(map[string]any{"artist": []any{name}},
		map[string]any{"musicbrainz_artistid": ids}, nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	credits := row.Values["artist_credits"].([]any)
	if len(credits) != 2 || credits[0].(map[string]any)["musicbrainz_id"] != ids[0] ||
		credits[1].(map[string]any)["musicbrainz_id"] != ids[1] {
		t.Fatal(row.Values)
	}
}
