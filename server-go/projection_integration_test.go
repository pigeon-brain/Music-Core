package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed projection_fixture.sql
var projectionFixtureSQL string

func projectionTestTransaction(t *testing.T) (context.Context, pgx.Tx) {
	t.Helper()
	dsn := os.Getenv("MUSIC_GO_PROJECTION_TEST_DSN")
	if dsn == "" {
		t.Skip("MUSIC_GO_PROJECTION_TEST_DSN is required for the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.Database, "musiccore_go_probe_") {
		t.Fatal("projection fixtures require a musiccore_go_probe_ disposable database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err = tx.Exec(ctx, projectionFixtureSQL); err != nil {
		t.Fatal(err)
	}
	return ctx, tx
}

func TestProjectionPostgresContracts(t *testing.T) {
	ctx, tx := projectionTestTransaction(t)
	permitted := []string{"public", "offline", "new", "scanning", "public"}
	// a003 has a malformed year. Python reads/casts only the representative
	// a001 year, so the unrelated track must neither fail nor change this album.
	before := projectionSourceSnapshot(t, ctx, tx)
	result, err := prepareProjection(ctx, tx, permitted)
	if err != nil || !result.Rebuilt || result.Count != 4 {
		t.Fatalf("cold projection: %+v %v", result, err)
	}
	var raw json.RawMessage
	var title, artist, search string
	var genres, ids, names []string
	err = tx.QueryRow(ctx, `SELECT payload,title_key,artist_key,search_text,genres,artist_ids,artist_names
 FROM album_projection_items WHERE scope_id=$1 AND release_id='multi'`, result.ScopeID).
		Scan(&raw, &title, &artist, &search, &genres, &ids, &names)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err = decoder.Decode(&got); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"title": "Ａlbum Straße", "year": "2024", "count": "3",
		"size_bytes": "18446744073709551618", "cover_id": "a002", "added": "2026-01-03T00:00:00+00:00", "disc_count": "2"} {
		if actual, ok := got[key].(json.Number); ok {
			if actual.String() != value {
				t.Errorf("%s = %v, want %s", key, actual, value)
			}
		} else if got[key] != value {
			t.Errorf("%s = %v, want %s", key, got[key], value)
		}
	}
	if got["has_art"] != true || !reflect.DeepEqual(got["artists"], []any{"Featured", "Literal, Group (CV: A, B)", "Manual Name"}) ||
		!reflect.DeepEqual(got["library_ids"], []any{"public"}) || !reflect.DeepEqual(got["formats"], []any{"FLAC", "MP3"}) {
		t.Fatalf("display/group metadata differs: %s", raw)
	}
	if value, err := got["duration"].(json.Number).Float64(); err != nil || value != 4 {
		t.Fatalf("duration = %v", got["duration"])
	}
	if title != "album strasse" || artist != "featured literal, group (cv: a, b) manual name" ||
		search != "album strasse featured literal, group (cv: a, b) manual name ambient jazz rock" ||
		!reflect.DeepEqual(genres, []string{"ambient", "jazz", "rock"}) ||
		!reflect.DeepEqual(ids, []string{"album-group", "conductor", "guest", "hidden-primary", "lyricist", "manual", "remixer", "writer"}) {
		t.Fatalf("search/membership differs: %q %q %q %v %v %v", title, artist, search, genres, ids, names)
	}
	if strings.Contains(strings.Join(names, " "), "private") || strings.Contains(strings.Join(names, " "), "unsupported") {
		t.Fatal("unauthorized/unsupported participant leaked")
	}
	var discs []struct {
		Number int    `json:"number"`
		Count  int    `json:"count"`
		Cover  string `json:"cover_id"`
	}
	encoded, _ := json.Marshal(got["discs"])
	if err := json.Unmarshal(encoded, &discs); err != nil || len(discs) != 2 || discs[0].Number != 1 ||
		discs[0].Count != 1 || discs[0].Cover != "a001" || discs[1].Number != 2 || discs[1].Count != 2 || discs[1].Cover != "a002" {
		t.Fatalf("disc summary differs: %s %v", encoded, err)
	}
	var loneHasDiscs, privateIncluded bool
	if err := tx.QueryRow(ctx, `SELECT payload ? 'discs' FROM album_projection_items WHERE scope_id=$1 AND release_id='lone'`, result.ScopeID).Scan(&loneHasDiscs); err != nil || loneHasDiscs {
		t.Fatal("a lone disc 2 must not synthesize a multi-disc album", err)
	}
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM album_projection_items WHERE scope_id=$1 AND release_id='private-release')`, result.ScopeID).Scan(&privateIncluded); err != nil || privateIncluded {
		t.Fatal("private album leaked", err)
	}
	if before != projectionSourceSnapshot(t, ctx, tx) {
		t.Fatal("projection changed source metadata, manual overrides or user state")
	}
	second, err := prepareProjection(ctx, tx, permitted)
	if err != nil || second.Rebuilt {
		t.Fatalf("unchanged revision was rebuilt: %+v %v", second, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE file_assets SET status='missing' WHERE id='a002'; UPDATE libraries SET catalog_revision=catalog_revision+1 WHERE id='public'`); err != nil {
		t.Fatal(err)
	}
	third, err := prepareProjection(ctx, tx, permitted)
	if err != nil || !third.Rebuilt {
		t.Fatalf("revision change was not rebuilt: %+v %v", third, err)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT (payload->>'count')::int FROM album_projection_items WHERE scope_id=$1 AND release_id='multi'`, result.ScopeID).Scan(&count); err != nil || count != 2 {
		t.Fatal("updated availability was not projected", count, err)
	}
	all, err := prepareProjection(ctx, tx, []string{"public", "private"})
	if err != nil {
		t.Fatal(err)
	}
	var libraryIDs []string
	if err := tx.QueryRow(ctx, `SELECT payload->'library_ids' FROM album_projection_items WHERE scope_id=$1 AND release_id='multi'`, all.ScopeID).Scan(&libraryIDs); err != nil || !reflect.DeepEqual(libraryIDs, []string{"public"}) {
		t.Fatal("representative library contract changed", libraryIDs, err)
	}
}

func TestProjectionPostgresEmptyScopePruningAndRollback(t *testing.T) {
	ctx, tx := projectionTestTransaction(t)
	initial, err := prepareProjection(ctx, tx, []string{"public"})
	if err != nil {
		t.Fatal(err)
	}
	// New permission variants, including unknown IDs, are separate scope hashes
	// even when their extant-library stamp is the same empty JSON array.
	for n := 0; n < 10; n++ {
		id := "unknown-" + string(rune('a'+n))
		result, err := prepareProjection(ctx, tx, []string{id})
		if err != nil || !result.Rebuilt || result.Count != 0 {
			t.Fatalf("empty scope: %+v %v", result, err)
		}
	}
	var scopes, items int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM album_projection_scopes`).Scan(&scopes); err != nil || scopes != 8 {
		t.Fatal("scope variants are not bounded at eight", scopes, err)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM album_projection_items WHERE scope_id=$1`, initial.ScopeID).Scan(&items); err != nil || items != 0 {
		t.Fatal("obsolete scope items did not cascade", items, err)
	}
	// A publication error after replacing rows must be rolled back as a unit.
	valid, err := prepareProjection(ctx, tx, []string{"public"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SAVEPOINT failed_projection; UPDATE file_assets SET tags=jsonb_set(tags,'{genre}','"[broken"') WHERE id='a001'; UPDATE libraries SET catalog_revision=catalog_revision+1 WHERE id='public'`); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareProjection(ctx, tx, []string{"public"}); err == nil {
		t.Fatal("malformed input unexpectedly published")
	}
	if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT failed_projection`); err != nil {
		t.Fatal(err)
	}
	ready, err := projectionReady(ctx, tx, valid.ScopeID, []string{"public"})
	if err != nil || !ready {
		t.Fatal("previous stamp was not preserved after rollback", err)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM album_projection_items WHERE scope_id=$1`, valid.ScopeID).Scan(&items); err != nil || items != valid.Count {
		t.Fatal("partial publication survived rollback", items, err)
	}
}

func TestProjectionPostgresMultipleBatches(t *testing.T) {
	ctx, tx := projectionTestTransaction(t)
	if _, err := tx.Exec(ctx, `INSERT INTO release_tracks SELECT 'batch-track-'||n,'batch-release-'||n FROM generate_series(1,405) n;
 INSERT INTO file_assets SELECT 'batch-asset-'||n,'public','batch-track-'||n,'2026-01-01T00:00:00+00:00',
 jsonb_build_object('album','Batch '||n),'1','available',false FROM generate_series(1,405) n`); err != nil {
		t.Fatal(err)
	}
	result, err := prepareProjection(ctx, tx, []string{"public"})
	if err != nil || result.Count != 408 {
		t.Fatalf("multi-batch publication: %+v %v", result, err)
	}
	var items int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM album_projection_items WHERE scope_id=$1`, result.ScopeID).Scan(&items); err != nil || items != 408 {
		t.Fatal("cursor/COPY batches lost albums", items, err)
	}
}

func projectionSourceSnapshot(t *testing.T, ctx context.Context, tx pgx.Tx) string {
	t.Helper()
	var result string
	err := tx.QueryRow(ctx, `SELECT jsonb_build_array(
 (SELECT jsonb_agg(to_jsonb(f) ORDER BY id) FROM file_assets f),
 (SELECT jsonb_agg(to_jsonb(a) ORDER BY asset_id,role,position) FROM track_artists a),
 (SELECT jsonb_agg(to_jsonb(i) ORDER BY asset_id) FROM artist_indexes i),
 (SELECT jsonb_agg(to_jsonb(u) ORDER BY user_id,release_id) FROM album_user_state u),
 (SELECT jsonb_agg(to_jsonb(l) ORDER BY id) FROM libraries l))::text`).Scan(&result)
	if err != nil {
		t.Fatal(err)
	}
	return result
}
