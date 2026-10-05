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

func TestDiscoveryMetadataPostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_DISCOVERY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_DISCOVERY_TEST_DSN")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable musiccore_go_probe_ database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal("disposable DB connection failed")
	}
	defer conn.Close(context.Background())
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, tracksFixtureSQL); err != nil {
		t.Fatal(err)
	}
	actor := principal{User: "owner", Libraries: []string{"public", "remote"}}
	full, err := hydrateTracks(ctx, tx, actor.User, []string{"a", "b", "r"})
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]bool{}
	for _, track := range full {
		for key := range track.Metadata {
			fields[key] = true
		}
	}
	pool, err := discoveryMetadataPool(ctx, tx, actor, nil, nil, fields, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(pool) != len(full) {
		t.Fatal("metadata candidate catalog changed")
	}
	for i, track := range full {
		compact := pool[i]["track"].(map[string]any)
		if compact["id"] != track.ID {
			t.Fatal("metadata candidate order changed")
		}
		left, _ := json.Marshal(track.Metadata)
		right, _ := json.Marshal(compact["metadata"])
		var want, got any
		if err = tracksDecode(left, &want); err != nil {
			t.Fatal(err)
		}
		if err = tracksDecode(right, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(want, got) {
			t.Fatalf("projected raw metadata differs from full hydration for synthetic asset %s", track.ID)
		}
	}
	// No fields means no user/provider/history payload or untyped SQL parameter.
	empty, err := discoveryMetadataPool(ctx, tx, actor, nil, nil, map[string]bool{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range empty {
		if len(candidate["track"].(map[string]any)["metadata"].(map[string]any)) != 0 {
			t.Fatal("empty field projection retained metadata")
		}
	}
	// Search index and raw hydrated rule values deliberately differ. Discovery
	// must evaluate the actual value and must not apply catalog's index rule.
	if _, err = tx.Exec(ctx, `UPDATE file_assets SET tags=tags||'{"genre":["NEW RAW"],"unused":null}'::jsonb WHERE id='a'`); err != nil {
		t.Fatal(err)
	}
	q, err := parseTracksQuery([]byte(`{"rule":{"kind":"condition","field":"genre","op":"contains","value":"new raw"}}`))
	if err != nil {
		t.Fatal(err)
	}
	pool, err = discoveryMetadataPool(ctx, tx, actor, []string{"a"}, nil, discoveryRuleFields(q.Rule), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	values := pool[0]["track"].(map[string]any)["metadata"].(map[string]any)
	allowed, err := evaluateDiscoveryRule(q.Rule, values, time.Now())
	if err != nil || allowed == nil || !*allowed || len(values) != 1 {
		t.Fatal("raw rule field semantics changed", err)
	}
	// The projection leaves list/numeric values intact for Python-like rules.
	if _, err = tx.Exec(ctx, `UPDATE file_assets SET tags=tags||'{"year":[2024,2025],"genre":[17,true],"unused_large":null}'::jsonb WHERE id='a'`); err != nil {
		t.Fatal(err)
	}
	pool, err = discoveryMetadataPool(ctx, tx, actor, []string{"a"}, nil, map[string]bool{"year": true, "genre": true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	values = pool[0]["track"].(map[string]any)["metadata"].(map[string]any)
	if len(values) != 2 || !reflect.DeepEqual(values["year"], []any{json.Number("2024"), json.Number("2025")}) || !reflect.DeepEqual(values["genre"], []any{json.Number("17"), true}) {
		t.Fatal("raw metadata type changed")
	}
	t.Log("projected raw metadata matches full hydration; stale normalized index, list/scalar types and empty-field SQL verified")
}
