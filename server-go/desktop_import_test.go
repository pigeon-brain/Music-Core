package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDesktopImportCanonical(t *testing.T) {
	a, e := desktopCanonicalJSON(`{"n":9007199254740993,"other":1e3,"nil":null}`)
	if e != nil {
		t.Fatal(e)
	}
	b, e := desktopCanonicalJSON(`{"nil":null,"other":1000.00,"n":9007199254740993}`)
	if e != nil || a != b {
		t.Fatal("semantic JSON values changed")
	}
	c, _ := desktopCanonicalJSON(`{"n":9007199254740992,"other":1000,"nil":null}`)
	if a == c {
		t.Fatal("large integer precision lost")
	}
	n, _ := desktopCanonicalJSON(`1`)
	o, _ := desktopCanonicalJSON(`{"$number":"1"}`)
	s, _ := desktopCanonicalJSON(`"1"`)
	if n == o || n == s {
		t.Fatal("JSON type collision")
	}
	for _, bad := range []string{`1e999999999`, `{"bad":"\ud800"}`, `NaN`, `{} {}`} {
		if _, e := desktopCanonicalJSON(bad); e == nil {
			t.Fatal("invalid JSON admitted")
		}
	}
	for _, value := range []string{"true", "false", "t", "f"} {
		if _, _, e := desktopImportCell(&value, "boolean", true); e != nil {
			t.Fatal("PostgreSQL boolean text rejected")
		}
	}
}
func TestDesktopImportPostgres(t *testing.T) {
	path := os.Getenv("MUSIC_GO_DESKTOP_IMPORT_FIXTURE")
	if path == "" {
		t.Skip("explicit synthetic SQLite fixture required")
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	dsn := os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	config, e := pgxpool.ParseConfig(dsn)
	if e != nil || !strings.HasPrefix(config.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("explicit disposable PostgreSQL database required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, e := pgxpool.NewWithConfig(ctx, config)
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	if e = initializeStandaloneDatabase(ctx, pool); e != nil {
		t.Fatal(e)
	}
	token := "synthetic-existing-desktop-key-123456789"
	empty := func(t *testing.T) {
		t.Helper()
		for name := range desktopImportContract() {
			var count int
			if e := pool.QueryRow(ctx, "SELECT count(*) FROM "+`"public"."`+name+`"`).Scan(&count); e != nil || count != 0 {
				t.Fatalf("failure retained rows in %s", name)
			}
		}
	}
	call := func(data []byte, sha, key string) (map[string]any, error) {
		t.Helper()
		file := filepath.Join(t.TempDir(), "transfer.ndjson")
		if e := os.WriteFile(file, data, 0600); e != nil {
			t.Fatal(e)
		}
		return importDesktopSnapshot(ctx, pool, file, sha, key, dsn)
	}
	t.Run("wrong key", func(t *testing.T) {
		if _, e := call(raw, desktopSHA(raw), "wrong-existing-key-123456789"); e == nil {
			t.Fatal("wrong key admitted")
		}
		empty(t)
	})
	t.Run("late wrong SHA rolls back", func(t *testing.T) {
		_, e := call(raw, strings.Repeat("0", 64), token)
		if e == nil || !strings.Contains(e.Error(), "checksum") {
			t.Fatalf("did not reach late checksum guard: %v", e)
		}
		empty(t)
	})
	t.Run("truncated snapshot rolls back", func(t *testing.T) {
		lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
		bad := bytes.Join(lines[:len(lines)-1], []byte("\n"))
		if _, e := call(bad, desktopSHA(bad), token); e == nil {
			t.Fatal("truncated snapshot admitted")
		}
		empty(t)
	})
	t.Run("extra row rolls back", func(t *testing.T) {
		bad := append(append([]byte(nil), raw...), []byte("{}\n")...)
		if _, e := call(bad, desktopSHA(bad), token); e == nil {
			t.Fatal("trailing data admitted")
		}
		empty(t)
	})
	t.Run("active owner refused", func(t *testing.T) {
		owner, e := acquireStandaloneOwner(ctx, pool)
		if e != nil {
			t.Fatal(e)
		}
		defer owner.Close(context.Background())
		if _, e := call(raw, desktopSHA(raw), token); e == nil {
			t.Fatal("active owner ignored")
		}
		empty(t)
	})
	t.Run("existing data preserved", func(t *testing.T) {
		scanJobsSQL(t, ctx, pool, `INSERT INTO libraries VALUES('keep','keep','keep','keep','not_scanned',NULL,'{}',1)`)
		if _, e := call(raw, desktopSHA(raw), token); e == nil {
			t.Fatal("populated target admitted")
		}
		var count int
		if e := pool.QueryRow(ctx, `SELECT count(*) FROM libraries WHERE id='keep' AND name='keep'`).Scan(&count); e != nil || count != 1 {
			t.Fatal("existing data changed")
		}
		scanJobsSQL(t, ctx, pool, `DELETE FROM libraries WHERE id='keep'`)
		empty(t)
	})
	t.Run("existing retry receipt preserved", func(t *testing.T) {
		scanJobsSQL(t, ctx, pool, `INSERT INTO analysis_retry_receipts
			(command_id,owner_id,provider_key,failure_version,state,created_at)
			VALUES ('keep','owner','fixture','fixture','unconfirmed',NOW())`)
		t.Cleanup(func() { scanJobsSQL(t, ctx, pool, `DELETE FROM analysis_retry_receipts WHERE command_id='keep'`) })
		if _, e := call(raw, desktopSHA(raw), token); e == nil {
			t.Fatal("target with a retry receipt admitted")
		}
		var state string
		if e := pool.QueryRow(ctx, `SELECT state FROM analysis_retry_receipts WHERE command_id='keep'`).Scan(&state); e != nil || state != "unconfirmed" {
			t.Fatal("existing retry receipt changed")
		}
		empty(t)
	})
	t.Run("unexpected target table refused", func(t *testing.T) {
		scanJobsSQL(t, ctx, pool, `CREATE TABLE desktop_unexpected (id integer)`)
		t.Cleanup(func() { scanJobsSQL(t, ctx, pool, `DROP TABLE desktop_unexpected`) })
		if _, e := call(raw, desktopSHA(raw), token); e == nil || !strings.Contains(e.Error(), "target schema validation") {
			t.Fatalf("unexpected target table was not refused by schema validation: %v", e)
		}
		empty(t)
	})
	t.Run("changed retry index refused", func(t *testing.T) {
		scanJobsSQL(t, ctx, pool, `ALTER INDEX ix_analysis_retry_failure_fence RENAME TO desktop_wrong_retry_index`)
		t.Cleanup(func() {
			scanJobsSQL(t, ctx, pool, `ALTER INDEX desktop_wrong_retry_index RENAME TO ix_analysis_retry_failure_fence`)
		})
		if _, e := call(raw, desktopSHA(raw), token); e == nil || !strings.Contains(e.Error(), "target schema validation") {
			t.Fatalf("changed retry index was not refused by schema validation: %v", e)
		}
		empty(t)
	})
	t.Run("atomic import preserves typed rows", func(t *testing.T) {
		result, e := call(raw, desktopSHA(raw), token)
		if e != nil {
			t.Fatal(e)
		}
		if result["verified"] != true || result["table_count"] != 41 {
			t.Fatal("missing verified receipt")
		}
		var number, title, cipher string
		var favorite bool
		var rating float64
		var art []byte
		if e = pool.QueryRow(ctx, `SELECT tags->>'number',tags->>'title' FROM file_assets WHERE id='asset'`).Scan(&number, &title); e != nil || number != "9007199254740993" || title != "눈 🎵" {
			t.Fatal("Unicode/large JSON number changed")
		}
		if e = pool.QueryRow(ctx, `SELECT ("values"->>'favorite')::boolean,("values"->>'rating')::float8 FROM core_user_state`).Scan(&favorite, &rating); e != nil || !favorite || rating != 4.5 {
			t.Fatal("preference changed")
		}
		if e = pool.QueryRow(ctx, `SELECT data FROM artwork_overrides`).Scan(&art); e != nil || !bytes.Equal(art, []byte{0, 255, 1}) {
			t.Fatal("binary changed")
		}
		if e = pool.QueryRow(ctx, `SELECT credential FROM remote_sources`).Scan(&cipher); e != nil || cipher != "opaque-sealed-fixture-ciphertext" {
			t.Fatal("sealed source credential changed")
		}
		if _, e = call(raw, desktopSHA(raw), token); e == nil {
			t.Fatal("second import overwrote data")
		}
	})
}
