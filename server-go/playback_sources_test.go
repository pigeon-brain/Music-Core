package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed playback_sources_fixture.json
var playbackSourcesFixture []byte

type playbackSourceCase struct {
	Name, Actor, Phase string
	Source, Origin     map[string]any
	IDs                []string                    `json:"ids"`
	IDsRange           *struct{ Start, Count int } `json:"ids_range"`
	Error              *struct {
		Status int
		Detail string
	}
}

type playbackSourceFixture struct {
	Now    string
	Actors map[string]struct {
		User      string   `json:"user_id"`
		Libraries []string `json:"library_ids"`
		Admin     bool
	}
	Dataset map[string][]map[string]any
	Cases   []playbackSourceCase
	Numbers []struct {
		Value    any
		Fallback int64
		Expected string
	}
	Bulk struct {
		Start, Count int
		Template     map[string]any
	}
}

func readPlaybackSourceFixture(t *testing.T) (playbackSourceFixture, time.Time) {
	t.Helper()
	var fixture playbackSourceFixture
	if err := tracksDecode(playbackSourcesFixture, &fixture); err != nil {
		t.Fatal(err)
	}
	now, err := time.Parse(time.RFC3339Nano, fixture.Now)
	if err != nil {
		t.Fatal(err)
	}
	return fixture, now
}

func playbackSourceFixtureID(number int) string {
	return fmt.Sprintf("00000000-0000-0000-0000-%012x", number)
}

func checkPlaybackSourceCase(t *testing.T, tc playbackSourceCase, ids []string, origin map[string]any, err error) {
	t.Helper()
	if tc.Error != nil {
		var failure *coreHTTPError
		if !errors.As(err, &failure) || failure.Status != tc.Error.Status || failure.Error() != tc.Error.Detail {
			t.Fatalf("source error differs: expected %d/%s; got %v", tc.Error.Status, tc.Error.Detail, err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	expected := tc.IDs
	if tc.IDsRange != nil {
		expected = make([]string, tc.IDsRange.Count)
		for i := range expected {
			expected[i] = playbackSourceFixtureID(tc.IDsRange.Start + i)
		}
	}
	if !reflect.DeepEqual(ids, expected) {
		t.Fatalf("ordered source IDs differ: received count=%d, expected count=%d", len(ids), len(expected))
	}
	raw, err := json.Marshal(origin)
	if err != nil {
		t.Fatal(err)
	}
	var normalized map[string]any
	if err = tracksDecode(raw, &normalized); err != nil {
		t.Fatal(err)
	}
	if !playbackFixtureEqual(normalized, tc.Origin) {
		t.Fatal("source origin differs from actual Python")
	}
}

func TestPlaybackSourcePurePythonFixtures(t *testing.T) {
	fixture, now := readPlaybackSourceFixture(t)
	checked := 0
	for _, tc := range fixture.Cases {
		if tc.Source["asset_ids"] != nil {
			t.Run(tc.Name, func(t *testing.T) {
				original, _ := json.Marshal(tc.Source)
				ids, origin, err := resolvePlaybackQueueSource(context.Background(), nil, principal{}, false, tc.Source, now)
				checkPlaybackSourceCase(t, tc, ids, origin, err)
				after, _ := json.Marshal(tc.Source)
				if string(original) != string(after) {
					t.Fatal("resolver mutated normalized source")
				}
			})
			checked++
		} else if values, ok := tc.Source["catalog_query"].(map[string]any); ok {
			_, err := playbackSourceQuery(values)
			if tc.Error != nil && tc.Error.Status == 422 && tc.Phase == "small" {
				t.Run(tc.Name, func(t *testing.T) { checkPlaybackSourceCase(t, tc, nil, nil, err) })
			} else if err != nil {
				t.Errorf("valid catalog query rejected: %s", tc.Name)
			}
			checked++
		}
	}
	q, err := playbackSourceQuery(map[string]any{})
	if err != nil || q.Limit != 100 || q.IncludeUnavailable {
		t.Fatal("catalog validation defaults changed")
	}
	t.Logf("%d actual Python selection/query normalization cases", checked)
	for _, tc := range fixture.Numbers {
		if playbackCollectionNumber(tc.Value, tc.Fallback).String() != tc.Expected {
			t.Fatal("album number coercion differs from actual Python")
		}
	}
	t.Logf("%d actual Python album number coercions", len(fixture.Numbers))
}

func playbackSourceFixtureTx(t *testing.T) (context.Context, pgx.Tx, playbackSourceFixture, time.Time) {
	t.Helper()
	dsn := os.Getenv("MUSIC_GO_PLAYBACK_SOURCES_TEST_DSN")
	if dsn == "" {
		t.Skip("disposable PostgreSQL sources fixture requires MUSIC_GO_PLAYBACK_SOURCES_TEST_DSN")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.Database, "musiccore_go_probe_") {
		t.Fatal("sources fixtures require a musiccore_go_probe_ disposable database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)
	connection, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal("disposable source fixture connection failed")
	}
	t.Cleanup(func() { _ = connection.Close(context.Background()) })
	tx, err := connection.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	// All relations used below are transaction-local TEMP tables. Persistent
	// catalog, session and token rows are never touched, even on test failure.
	if _, err = tx.Exec(ctx, tracksFixtureSQL); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `CREATE TEMP TABLE playlists(id varchar PRIMARY KEY,owner_id varchar,name varchar,kind varchar,rule json,entries json,sort_by varchar,"limit" integer,version integer) ON COMMIT DROP`); err != nil {
		t.Fatal(err)
	}
	fixture, now := readPlaybackSourceFixture(t)
	tables := []string{"libraries", "release_tracks", "release_redirects", "artist_redirects", "file_assets", "track_artists", "catalog_index", "catalog_user_tags", "artist_indexes", "user_tags", "core_user_state", "provider_user_state", "listen_events", "playlists"}
	for _, table := range tables {
		if _, err = tx.Exec(ctx, `TRUNCATE pg_temp.`+table); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range tables {
		for _, row := range fixture.Dataset[table] {
			raw, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx, `INSERT INTO pg_temp.`+table+` SELECT (json_populate_record(NULL::pg_temp.`+table+`,$1::json)).*`, json.RawMessage(raw)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return ctx, tx, fixture, now
}

func TestPlaybackSourcesPostgres(t *testing.T) {
	ctx, tx, fixture, now := playbackSourceFixtureTx(t)
	bulk := func(start, count int) {
		t.Helper()
		raw, err := json.Marshal(fixture.Bulk.Template)
		if err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, `INSERT INTO pg_temp.file_assets SELECT (json_populate_record(NULL::pg_temp.file_assets,
 ($1::jsonb || jsonb_build_object('id','00000000-0000-0000-0000-'||lpad(to_hex(n),12,'0'),'relative_path','bulk/'||n::text))::json)).*
 FROM generate_series($2::integer,$2::integer+$3::integer-1) AS g(n)`, json.RawMessage(raw), start, count)
		if err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, `INSERT INTO pg_temp.catalog_index SELECT '00000000-0000-0000-0000-'||lpad(to_hex(n),12,'0'),'bulk','','bulk','{"title":["bulk"]}'::json
 FROM generate_series($1::integer,$1::integer+$2::integer-1) AS g(n)`, start, count)
		if err != nil {
			t.Fatal(err)
		}
	}
	phases := []string{"small", "maximum", "overflow"}
	checked := 0
	for _, phase := range phases {
		if phase == "maximum" {
			bulk(fixture.Bulk.Start, fixture.Bulk.Count)
		}
		if phase == "overflow" {
			bulk(fixture.Bulk.Start+fixture.Bulk.Count, 1)
		}
		for _, tc := range fixture.Cases {
			if tc.Phase != phase {
				continue
			}
			t.Run(tc.Name, func(t *testing.T) {
				actor := fixture.Actors[tc.Actor]
				original, _ := json.Marshal(tc.Source)
				ids, origin, err := resolvePlaybackQueueSource(ctx, tx, principal{User: actor.User, Libraries: actor.Libraries}, actor.Admin, tc.Source, now)
				checkPlaybackSourceCase(t, tc, ids, origin, err)
				after, _ := json.Marshal(tc.Source)
				if string(original) != string(after) {
					t.Fatal("resolver mutated normalized source")
				}
			})
			checked++
		}
	}
	// A deterministic reporting count, without exposing synthetic row payloads.
	t.Logf("%d actual Python source cases; temporary PostgreSQL catalog; full queue/collection bounds", checked)
}
