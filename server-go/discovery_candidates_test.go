package main

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func discoveryPoolIDs(t *testing.T, pool []map[string]any) []string {
	t.Helper()
	ids := []string{}
	for _, candidate := range pool {
		ids = append(ids, candidate["track"].(map[string]any)["id"].(string))
	}
	return ids
}

func TestDiscoveryCandidateEmptySubset(t *testing.T) {
	// No DB access or nil-as-library confusion for an empty source allocation.
	pool, err := discoveryCandidatePool(context.Background(), nil, principal{}, nil, []string{}, nil, true, time.Now())
	if err != nil || pool == nil || len(pool) != 0 {
		t.Fatal("empty subset queried or expanded the catalog", err)
	}
}

func TestDiscoveryCandidatesPostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_DISCOVERY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_DISCOVERY_TEST_DSN")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.Database, "musiccore_go_probe_") {
		t.Fatal("requires a musiccore_go_probe_ disposable database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	connection, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal("disposable database connection failed")
	}
	defer connection.Close(context.Background())
	tx, err := connection.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, tracksFixtureSQL); err != nil {
		t.Fatal(err)
	}
	actor := principal{User: "owner", Libraries: []string{"public", "offline", "new", "remote"}}
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	query := func(raw string, subset, excluded []string, artists bool) []map[string]any {
		t.Helper()
		q, err := parseTracksQuery([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		pool, err := discoveryCandidatePool(ctx, tx, actor, q.Rule, subset, excluded, artists, now)
		if err != nil {
			t.Fatal(err)
		}
		return pool
	}
	pool := query(`{}`, nil, nil, true)
	if ids := discoveryPoolIDs(t, pool); !reflect.DeepEqual(ids, []string{"a", "b", "r"}) {
		t.Fatal("permission, availability, index, duplicate or catalog order changed", ids)
	}
	subset := []string{"r", "a", "r", "p", "x", "d", "b", "m", "o", "n", "absent"}
	if ids := discoveryPoolIDs(t, query(`{}`, subset, nil, true)); !reflect.DeepEqual(ids, []string{"r", "a", "b"}) {
		t.Fatal("ranked/playlist first occurrence order changed", ids)
	}
	if ids := discoveryPoolIDs(t, query(`{}`, nil, []string{"ra"}, false)); !reflect.DeepEqual(ids, []string{"b", "r"}) {
		t.Fatal("excluded recordings were not removed", ids)
	}
	for _, tc := range []struct {
		Body string
		IDs  []string
	}{
		{`{"rule":{"kind":"condition","field":"user.mood","op":"contains","value":"calm"}}`, []string{"a"}},
		{`{"rule":{"kind":"condition","field":"rating","op":"missing"}}`, []string{"a", "r"}},
		{`{"rule":{"kind":"condition","field":"favorite","op":"eq","value":false}}`, []string{"a", "b"}},
		{`{"rule":{"kind":"condition","field":"total_play_count","op":"gte","value":10}}`, []string{"a"}},
		{`{"rule":{"kind":"not","children":[{"kind":"condition","field":"genre","op":"contains","value":"j-pop"}]}}`, []string{"r"}},
		{`{"rule":{"kind":"any","children":[{"kind":"condition","field":"user.mood","op":"exists"},{"kind":"condition","field":"year","op":"gte","value":2005}]}}`, []string{"a", "r"}},
	} {
		if ids := discoveryPoolIDs(t, query(tc.Body, nil, nil, false)); !reflect.DeepEqual(ids, tc.IDs) {
			t.Fatalf("SQL rule changed: %s: %v", tc.Body, ids)
		}
	}
	full, err := hydrateTracks(ctx, tx, actor.User, []string{"a", "b", "r"})
	if err != nil {
		t.Fatal(err)
	}
	legacy := make([]map[string]any, len(full))
	for i, track := range full {
		raw, _ := json.Marshal(track)
		var values map[string]any
		if err := tracksDecode(raw, &values); err != nil {
			t.Fatal(err)
		}
		legacy[i] = map[string]any{"track": values, "method": "library", "similarity": nil}
		pool[i]["method"], pool[i]["similarity"] = "library", nil
		compactKeys, err := discoveryArtistKeys(pool[i]["track"].(map[string]any))
		if err != nil {
			t.Fatal(err)
		}
		fullKeys, err := discoveryArtistKeys(values)
		if err != nil || !reflect.DeepEqual(compactKeys, fullKeys) {
			t.Fatal("structured artist key projection differs from hydration", err)
		}
	}
	// Compare selected full responses, not only IDs. This covers source counts,
	// reasons, scarcity and the last artist/album in the history window.
	for count := 1; count <= 5; count++ {
		for gap := 0; gap <= 2; gap++ {
			recipe := discoveryChooseRecipe{Sources: []discoveryChooseSource{{Name: "library", Kind: "library", Weight: 100}}, Count: count, ArtistGap: gap, AlbumGap: gap}
			want, err := chooseDiscovery(recipe, [][]map[string]any{legacy}, "candidate-projection", []map[string]any{legacy[0]["track"].(map[string]any)}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			got, err := chooseDiscovery(recipe, [][]map[string]any{pool}, "candidate-projection", []map[string]any{pool[0]["track"].(map[string]any)}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := hydrateDiscoverySelection(ctx, tx, actor.User, got); err != nil {
				t.Fatal(err)
			}
			wantJSON, _ := json.Marshal(want)
			gotJSON, _ := json.Marshal(got)
			var wantValue, gotValue any
			if err := tracksDecode(wantJSON, &wantValue); err != nil {
				t.Fatal(err)
			}
			if err := tracksDecode(gotJSON, &gotValue); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(wantValue, gotValue) {
				t.Fatalf("compact selection/full hydration changed discovery response: count=%d gap=%d", count, gap)
			}
		}
	}
	// Null overrides and unrelated large metadata must not be retained in the
	// candidate rows. Full hydration remains available after selection.
	if _, err := tx.Exec(ctx, `UPDATE artist_indexes SET "values"='{"artist":null,"artist_ids":null}' WHERE asset_id='a';
 UPDATE file_assets SET tags=tags||jsonb_build_object('unused_large_metadata',repeat('x',65536)) WHERE id='a'`); err != nil {
		t.Fatal(err)
	}
	compact := query(`{}`, []string{"a"}, nil, true)[0]["track"].(map[string]any)
	if keys, err := discoveryArtistKeys(compact); err != nil || len(keys) != 0 {
		t.Fatal("null structured artist override restored raw artist", err)
	}
	if raw, _ := json.Marshal(compact); len(raw) > 256 {
		t.Fatal("candidate retained unrelated full metadata")
	}
	if _, err := tx.Exec(ctx, `UPDATE core_user_state SET "values"='{"artist":["Manual"],"artist_ids":["manual-id"]}' WHERE user_id='owner' AND recording_id='ra'`); err != nil {
		t.Fatal(err)
	}
	compact = query(`{}`, []string{"a"}, nil, true)[0]["track"].(map[string]any)
	if keys, err := discoveryArtistKeys(compact); err != nil || !reflect.DeepEqual(keys, map[string]struct{}{"id:manual-id": {}}) {
		t.Fatal("core artist override precedence changed", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO file_assets SELECT 'bulk-'||n,'public','ta','bulk/'||n,'available',
 '{"title":"Bulk"}'::jsonb,'2026-01-01','bulk',false FROM generate_series(1,20001) AS g(n);
 INSERT INTO catalog_index SELECT 'bulk-'||n,'bulk','artist','album','{}'::json FROM generate_series(1,20001) AS g(n)`); err != nil {
		t.Fatal(err)
	}
	if rows := query(`{}`, nil, nil, false); len(rows) != 20004 {
		t.Fatal("discovery accidentally inherited the queue/page candidate limit", len(rows))
	}
	t.Log("temporary PostgreSQL: compact ordering, six rules, artist overrides, 15 full selection responses, 20,001 additional candidates")
}
