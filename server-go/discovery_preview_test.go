package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed discovery_preview_fixture.json
var discoveryPreviewFixtureJSON []byte

type discoveryPreviewFixture struct {
	Now    string
	Actors map[string]struct {
		User      string   `json:"user_id"`
		Libraries []string `json:"library_ids"`
		Admin     bool
	}
	Dataset map[string][]map[string]any
	Cases   []struct {
		Name, Actor    string
		Body           json.RawMessage
		Exclude        []string `json:"exclude_assets"`
		Targets        []int    `json:"source_targets"`
		Cancelled      bool
		Config         map[string]json.RawMessage `json:"provider_config"`
		FactoryFailure *string                    `json:"provider_factory_failure"`
		Expected       map[string]any
		Error          *struct {
			Status int
			Detail string
		}
	}
}

func readDiscoveryPreviewFixture(t *testing.T) (discoveryPreviewFixture, time.Time) {
	t.Helper()
	var fixture discoveryPreviewFixture
	if err := tracksDecode(discoveryPreviewFixtureJSON, &fixture); err != nil {
		t.Fatal(err)
	}
	now, err := time.Parse(time.RFC3339Nano, fixture.Now)
	if err != nil {
		t.Fatal(err)
	}
	return fixture, now
}

// All rows are synthetic, loaded into connection-local relations which hide
// every persistent relation used by these cases. A rollback drops the fixture.
func loadDiscoveryPreviewFixture(ctx context.Context, tx pgx.Tx, fixture discoveryPreviewFixture) error {
	if _, err := tx.Exec(ctx, tracksFixtureSQL); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE playlists(id varchar PRIMARY KEY,owner_id varchar,name varchar,kind varchar,rule json,entries json,sort_by varchar,"limit" integer,version integer) ON COMMIT DROP;
 CREATE TEMP TABLE provider_mappings(instance varchar,external_id varchar,asset_id varchar) ON COMMIT DROP;`); err != nil {
		return err
	}
	tables := []string{"libraries", "release_tracks", "release_redirects", "artist_redirects", "file_assets", "track_artists", "catalog_index", "catalog_user_tags", "artist_indexes", "user_tags", "core_user_state", "provider_user_state", "listen_events", "playlists", "provider_mappings"}
	for _, table := range tables {
		if _, err := tx.Exec(ctx, `TRUNCATE pg_temp.`+table); err != nil {
			return err
		}
		for _, row := range fixture.Dataset[table] {
			raw, err := json.Marshal(row)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO pg_temp.`+table+` SELECT (json_populate_record(NULL::pg_temp.`+table+`,$1::json)).*`, json.RawMessage(raw)); err != nil {
				return fmt.Errorf("synthetic fixture table %s: %w", table, err)
			}
		}
	}
	return nil
}

func TestDiscoveryPreviewPostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_DISCOVERY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_DISCOVERY_TEST_DSN")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable musiccore_go_probe_ database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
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
	fixture, now := readDiscoveryPreviewFixture(t)
	if err := loadDiscoveryPreviewFixture(ctx, tx, fixture); err != nil {
		t.Fatal(err)
	}
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			body, err := parseDiscoveryPreviewInput(tc.Body)
			if err != nil {
				t.Fatal("actual Python normalized input rejected", err)
			}
			a := fixture.Actors[tc.Actor]
			actor := principal{User: a.User, Libraries: a.Libraries}
			if a.Admin {
				actor.Libraries = []string{}
				for _, row := range fixture.Dataset["libraries"] {
					actor.Libraries = append(actor.Libraries, row["id"].(string))
				}
			}
			err = checkMixRecipeReferences(ctx, tx, actor, body.Recipe)
			if err != nil && tc.Error != nil {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != tc.Error.Status || failure.Error() != tc.Error.Detail {
					t.Fatalf("actual Python reference error differs: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			choose, sources, rule, err := discoverySettings(body.Recipe)
			if err != nil {
				t.Fatal(err)
			}
			seeds := make([]discoverySeed, len(sources))
			remote := map[string][]sonicCandidate{}
			failed := map[string]bool{}
			for i, source := range sources {
				if source.Kind != "sonic" || (tc.Targets != nil && tc.Targets[i] == 0) {
					continue
				}
				seeds[i], err = discoverySeedExternal(ctx, tx, source.Seed)
				if err != nil {
					t.Fatal(err)
				}
				if !seeds[i].Found {
					continue
				}
				external := seeds[i].External
				raw := tc.Config[external]
				if tc.Cancelled || tc.FactoryFailure != nil || (len(raw) > 0 && raw[0] == '{') {
					failed[external] = true
					continue
				}
				candidates := []sonicCandidate{}
				if len(raw) > 0 {
					if err := json.Unmarshal(raw, &candidates); err != nil {
						t.Fatal(err)
					}
				}
				remote[external] = candidates
			}
			got, err := discoveryPreviewSnapshot(ctx, tx, actor, body, choose, sources, rule, tc.Exclude, tc.Targets, seeds, remote, failed, now, nil)
			if tc.Error != nil {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != tc.Error.Status || failure.Error() != tc.Error.Detail {
					t.Fatalf("actual Python source resolution error differs: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !playbackFixtureEqual(got, tc.Expected) {
				// Synthetic payloads only; diagnose the first unequal top-level field.
				for key, want := range tc.Expected {
					if !playbackFixtureEqual(got[key], want) {
						t.Fatalf("actual Python full response differs at %s: got=%v expected=%v", key, got[key], want)
					}
				}
				t.Fatal("actual Python full response shape differs")
			}
		})
	}
	t.Logf("%d actual Python full Preview responses/errors; synthetic PostgreSQL only", len(fixture.Cases))
}
