package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestStandaloneMigrationSourceIntegrity(t *testing.T) {
	b, e := standaloneUpgradeBundleRead()
	if e != nil {
		t.Fatal(e)
	}
	if len(b.Steps) != 30 {
		t.Fatal("migration chain count changed")
	}
	for _, step := range b.Steps {
		data, e := os.ReadFile(filepath.Join("..", "migrations", "versions", step.Source))
		if e != nil {
			t.Fatal(e)
		}
		h := sha256.Sum256(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
		if hex.EncodeToString(h[:]) != step.SourceHash {
			t.Fatal("original migration changed; regenerate and review SQL, backfill and structural signatures", step.Revision)
		}
	}
}
func migrationFixtureAt(t *testing.T, index int) (context.Context, *pgxpool.Pool, standaloneUpgradeBundle) {
	t.Helper()
	ctx, pool := bootstrapPostgresFixture(t)
	b, e := standaloneUpgradeBundleRead()
	if e != nil {
		t.Fatal(e)
	}
	scanJobsSQL(t, ctx, pool, `CREATE TABLE alembic_version(version_num varchar(32) NOT NULL, CONSTRAINT alembic_version_pkc PRIMARY KEY(version_num))`)
	tx, e := pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	for _, step := range b.Steps[:index+1] {
		if _, e = tx.Exec(ctx, step.SQL); e != nil {
			t.Fatal(e)
		}
		if step.Backfill {
			if e = standaloneBackfillImportReceipts(ctx, tx); e != nil {
				t.Fatal(e)
			}
		}
	}
	if _, e = tx.Exec(ctx, `INSERT INTO alembic_version VALUES($1)`, b.Steps[index].Revision); e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	return ctx, pool, b
}
func TestStandaloneUpgradeEveryKnownRevision(t *testing.T) {
	b, e := standaloneUpgradeBundleRead()
	if e != nil {
		t.Fatal(e)
	}
	for index, step := range b.Steps {
		t.Run(step.Revision, func(t *testing.T) {
			ctx, pool, _ := migrationFixtureAt(t, index)
			scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report) VALUES('synthetic-preserved','Synthetic','synthetic:','synthetic','complete','{}')`)
			scanJobsSQL(t, ctx, pool, `INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked) VALUES('synthetic-token','synthetic-user','synthetic-digest','["synthetic-preserved"]',true)`)
			scanJobsSQL(t, ctx, pool, `INSERT INTO playlists(id,owner_id,name,kind,rule,entries,sort_by,"limit",version) VALUES('synthetic-list','synthetic-user','合成 🎵','STATIC','null','["a","b","a"]','title',100,7)`)
			if index >= 2 {
				scanJobsSQL(t, ctx, pool, `INSERT INTO scan_jobs(id,library_id,status,created_at,progress,error)
VALUES('synthetic-failed','synthetic-preserved','failed','2026-01-01T00:00:00Z','{"folder_path":"unproven"}','Synthetic failure')`)
			}
			plan, e := upgradeStandaloneDatabase(ctx, pool, false)
			if e != nil || plan.Applied || plan.Current != step.Revision || len(plan.Pending) != len(b.Steps)-index-1 {
				t.Fatal(plan, e)
			}
			plan, e = upgradeStandaloneDatabase(ctx, pool, true)
			if e != nil || !plan.Applied {
				t.Fatal(plan, e)
			}
			var revision, user, grants, entries string
			var revoked bool
			var version int
			if e = pool.QueryRow(ctx, `SELECT version_num FROM alembic_version`).Scan(&revision); e != nil || revision != b.Head {
				t.Fatal(revision, e)
			}
			if e = pool.QueryRow(ctx, `SELECT user_id,library_ids::text,revoked FROM api_tokens`).Scan(&user, &grants, &revoked); e != nil || user != "synthetic-user" || !revoked || grants != `["synthetic-preserved"]` {
				t.Fatal("token grant/revocation changed", user, grants, revoked, e)
			}
			if e = pool.QueryRow(ctx, `SELECT entries::text,version FROM playlists`).Scan(&entries, &version); e != nil || entries != `["a","b","a"]` || version != 7 {
				t.Fatal("playlist order/duplicate/version changed", entries, version, e)
			}
			if index >= 2 {
				var progress, scanError string
				var inferred bool
				if e = pool.QueryRow(ctx, `SELECT progress::text,error,EXISTS(SELECT 1 FROM scan_job_requests WHERE job_id=j.id)
FROM scan_jobs j WHERE id='synthetic-failed'`).Scan(&progress, &scanError, &inferred); e != nil ||
					progress != `{"folder_path":"unproven"}` || scanError != "Synthetic failure" || inferred {
					t.Fatal("upgrade changed historical scan or invented its scope", e)
				}
			}
			if _, e = upgradeStandaloneDatabase(ctx, pool, true); e != nil {
				t.Fatal("repeat upgrade failed", e)
			}
		})
	}
	// The fresh bootstrap snapshot must have exactly the same structural signature.
	ctx, pool := bootstrapPostgresFixture(t)
	if e = initializeStandaloneDatabase(ctx, pool); e != nil {
		t.Fatal(e)
	}
	if _, e = upgradeStandaloneDatabase(ctx, pool, false); e != nil {
		t.Fatal("bootstrap and original Alembic head differ", e)
	}
}
func TestStandaloneUpgradeReceiptBackfill(t *testing.T) {
	ctx, pool, b := migrationFixtureAt(t, 16) // b914: immediately before receipts backfill.
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report) VALUES('synthetic-library','Synthetic','synthetic:','synthetic','complete','{}')`)
	jobs := []struct {
		ID, Created, Status string
		Snapshot, Result    any
	}{
		{"01", "2000-01-01", "applied", map[string]any{"library_id": "synthetic-library", "source": "MusicBee XML"}, map[string]any{"applied": 3}},
		{"02", "2000-01-02", "applied", map[string]any{"library_id": "synthetic-library", "source": "Navidrome"}, map[string]any{"applied": 2}},
		{"03", "2000-01-03", "applied", map[string]any{"library_id": "synthetic-library", "source": "MusicBee CSV"}, map[string]any{"applied": 4, "estimated_time": false}},
		{"04", "2000-01-04", "preview", map[string]any{"library_id": "synthetic-library", "source": "MusicBee CSV"}, nil},
		{"05", "2000-01-05", "applied", map[string]any{"library_id": "deleted-library", "source": "MusicBee CSV"}, map[string]any{"applied": 9}},
		{"06", "2000-01-06", "applied", map[string]any{"library_id": "synthetic-library"}, nil},
	}
	for _, j := range jobs {
		snapshot, _ := json.Marshal(j.Snapshot)
		result, _ := json.Marshal(j.Result)
		scanJobsSQL(t, ctx, pool, `INSERT INTO state_imports(id,user_id,created_at,status,snapshot,result) VALUES($1,'synthetic-owner',$2,$3,$4::json,$5::json)`, j.ID, j.Created, j.Status, string(snapshot), string(result))
	}
	if _, e := upgradeStandaloneDatabase(ctx, pool, true); e != nil {
		t.Fatal(e)
	}
	var actual []map[string]any
	rows, e := pool.Query(ctx, `SELECT row_to_json(r)::text FROM (SELECT * FROM state_import_receipts ORDER BY user_id,library_id,service) r`)
	if e != nil {
		t.Fatal(e)
	}
	for rows.Next() {
		var raw string
		var value map[string]any
		if e = rows.Scan(&raw); e != nil {
			t.Fatal(e)
		}
		if e = tracksDecode([]byte(raw), &value); e != nil {
			t.Fatal(e)
		}
		actual = append(actual, value)
	}
	rows.Close()
	var oracle struct {
		Receipts []map[string]any `json:"receipt_oracle"`
	}
	if e = tracksDecode(standaloneUpgradeManifest, &oracle); e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(actual, oracle.Receipts) {
		t.Fatal("Go data migration differs from actual Python", actual, oracle.Receipts)
	}
	var version string
	if e = pool.QueryRow(ctx, `SELECT version_num FROM alembic_version`).Scan(&version); e != nil || version != b.Head {
		t.Fatal(version, e)
	}
}
func TestStandaloneUpgradeRefusalAndRollback(t *testing.T) {
	for _, mode := range []string{"unknown", "multiple markers", "missing column", "removed not null", "altered constraint", "extra table", "active owner", "injected DDL failure", "bad receipt data"} {
		t.Run(mode, func(t *testing.T) {
			ctx, pool, b := migrationFixtureAt(t, 16)
			switch mode {
			case "unknown":
				scanJobsSQL(t, ctx, pool, `UPDATE alembic_version SET version_num='unknown'`)
			case "multiple markers":
				scanJobsSQL(t, ctx, pool, `INSERT INTO alembic_version VALUES('extra')`)
			case "missing column":
				scanJobsSQL(t, ctx, pool, `ALTER TABLE libraries DROP COLUMN root_identity`)
			case "removed not null":
				scanJobsSQL(t, ctx, pool, `ALTER TABLE libraries ALTER COLUMN name DROP NOT NULL`)
			case "altered constraint":
				scanJobsSQL(t, ctx, pool, `ALTER TABLE provider_mappings DROP CONSTRAINT provider_mappings_instance_external_id_key`)
			case "extra table":
				scanJobsSQL(t, ctx, pool, `CREATE TABLE preserve_custom(value text);INSERT INTO preserve_custom VALUES('preserved')`)
			case "active owner":
				owner, e := acquireStandaloneOwner(ctx, pool)
				if e != nil {
					t.Fatal(e)
				}
				defer owner.Close(context.Background())
			case "injected DDL failure":
				b.Steps[18].SQL += ` SELECT nonexistent_migration_function();`
			case "bad receipt data":
				scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report) VALUES('synthetic-library','Synthetic','synthetic:','synthetic','complete','{}')`)
				scanJobsSQL(t, ctx, pool, `INSERT INTO state_imports(id,user_id,created_at,status,snapshot,result) VALUES('bad','synthetic','2000','applied','{"library_id":"synthetic-library","source":null}','{}')`)
			}
			var before string
			_ = pool.QueryRow(ctx, `SELECT string_agg(version_num,',' ORDER BY version_num) FROM alembic_version`).Scan(&before)
			if _, e := upgradeStandaloneDatabaseWith(ctx, pool, true, b); e == nil {
				t.Fatal("unsafe/failed migration accepted", mode)
			}
			var after string
			_ = pool.QueryRow(ctx, `SELECT string_agg(version_num,',' ORDER BY version_num) FROM alembic_version`).Scan(&after)
			if before != after {
				t.Fatal("failed migration advanced marker")
			}
			var receiptsExist bool
			if e := pool.QueryRow(ctx, `SELECT to_regclass('state_import_receipts') IS NOT NULL`).Scan(&receiptsExist); e != nil || receiptsExist {
				t.Fatal("failed migration left partial DDL/backfill", receiptsExist, e)
			}
		})
	}
}
