package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Opt-in diagnostics run only against an owned disposable clone. Plans and
// profiles can contain private database values; they are not public reports.
func TestTracksPostgresProfile(t *testing.T) {
	directory := os.Getenv("GO_TRACKS_PROFILE_DIR")
	if directory == "" {
		t.Skip("GO_TRACKS_PROFILE_DIR is required for private diagnostics")
	}
	cfg, err := pgx.ParseConfig(os.Getenv("MUSIC_GO_TRACKS_TEST_DSN"))
	if err != nil || !strings.HasPrefix(cfg.Database, "musiccore_go_probe_") {
		t.Fatal("profiling requires a musiccore_go_probe_ disposable database")
	}
	cfg.RuntimeParams["plan_cache_mode"] = "force_custom_plan"
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	actor := principal{User: "owner"}
	rows, err := tx.Query(ctx, "SELECT id FROM libraries ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		actor.Libraries = append(actor.Libraries, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		t.Fatal(err)
	}
	plans := map[string]map[string]json.RawMessage{}
	queries := []tracksQuery{}
	for _, sort := range []string{"title", "year", "total_play_count"} {
		q, _ := parseTracksQuery([]byte(`{"sort_by":"` + sort + `","limit":100}`))
		queries = append(queries, q)
		p, err := newTracksPlan(actor, actor.Libraries, q, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		plans[sort] = map[string]json.RawMessage{}
		explain := func(name, sql string, args ...any) {
			var plan json.RawMessage
			if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) "+sql, args...).Scan(&plan); err != nil {
				t.Fatal(err)
			}
			plans[sort][name] = plan
		}
		explain("count", p.statement("count(*)", ""), p.args...)
		order := ""
		if sort == "title" {
			p.join("index")
			order = "ci.title"
		} else {
			order = p.value(sort)
		}
		limit, offset := p.bind(q.Limit), p.bind(q.Offset)
		sql := p.statement("f.id", " ORDER BY "+order+" ASC NULLS LAST, f.id ASC NULLS LAST LIMIT "+limit+" OFFSET "+offset)
		explain("page_ids", sql, p.args...)
		rows, err := tx.Query(ctx, sql, p.args...)
		if err != nil {
			t.Fatal(err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		explain("hydrate", tracksHydrateSQL, ids, actor.User)
	}
	raw, err := json.Marshal(plans)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(directory, "tracks-plans-private.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	profile, err := os.Create(filepath.Join(directory, "tracks-cpu-private.pprof"))
	if err != nil {
		t.Fatal(err)
	}
	defer profile.Close()
	if err = pprof.StartCPUProfile(profile); err != nil {
		t.Fatal(err)
	}
	defer pprof.StopCPUProfile()
	for _, q := range queries {
		for range 120 {
			if _, err := queryTracks(ctx, tx, actor, q); err != nil {
				t.Fatal(err)
			}
		}
	}
}
