package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func bootstrapPostgresFixture(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	ctx, fixture, _ := scanJobsPostgresFixture(t)
	id, err := documentID()
	if err != nil {
		t.Fatal(err)
	}
	// A quoted identifier exercises qualification instead of relying on a plain
	// search_path string. All objects remain inside this test-owned schema.
	schema := "bootstrap." + strings.ReplaceAll(id, "-", "")
	namespace := pgx.Identifier{schema}.Sanitize()
	scanJobsSQL(t, ctx, fixture.pool, "CREATE SCHEMA "+namespace)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := fixture.pool.Exec(cleanup, "DROP SCHEMA "+namespace+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	config := fixture.pool.Config().Copy()
	config.ConnConfig.RuntimeParams["search_path"] = namespace
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return ctx, pool
}

func TestStandaloneDatabaseBootstrapPostgres(t *testing.T) {
	t.Run("initialize and preserve data on repeat", func(t *testing.T) {
		ctx, pool := bootstrapPostgresFixture(t)
		if err := initializeStandaloneDatabase(ctx, pool); err != nil {
			t.Fatal(err)
		}
		var tables int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND c.relkind='r'`).Scan(&tables); err != nil || tables != 43 {
			t.Fatalf("expected 43 canonical tables: %d, %v", tables, err)
		}
		scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report,catalog_revision) VALUES('synthetic-preserved','Synthetic','synthetic:','synthetic','not_scanned','{}',1)`)
		if err := initializeStandaloneDatabase(ctx, pool); err != nil {
			t.Fatal(err)
		}
		var name, revision string
		if err := pool.QueryRow(ctx, `SELECT name FROM libraries WHERE id='synthetic-preserved'`).Scan(&name); err != nil || name != "Synthetic" {
			t.Fatal("repeat initialization changed existing data", err)
		}
		if err := pool.QueryRow(ctx, `SELECT version_num FROM alembic_version`).Scan(&revision); err != nil || revision != standaloneSchemaHead {
			t.Fatal("revision mismatch", err)
		}
		scanJobsSQL(t, ctx, pool, `UPDATE alembic_version SET version_num='synthetic-unknown'`)
		if err := initializeStandaloneDatabase(ctx, pool); !errors.Is(err, errBootstrapRevision) {
			t.Fatalf("unknown revision was accepted: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT version_num FROM alembic_version`).Scan(&revision); err != nil || revision != "synthetic-unknown" {
			t.Fatal("unknown revision was overwritten", err)
		}
	})
	t.Run("reject nonempty schema", func(t *testing.T) {
		ctx, pool := bootstrapPostgresFixture(t)
		scanJobsSQL(t, ctx, pool, `CREATE TABLE keep_me(value text); INSERT INTO keep_me VALUES('synthetic-kept')`)
		if err := initializeStandaloneDatabase(ctx, pool); !errors.Is(err, errBootstrapNonempty) {
			t.Fatal("nonempty schema was accepted", err)
		}
		var value string
		if err := pool.QueryRow(ctx, `SELECT value FROM keep_me`).Scan(&value); err != nil || value != "synthetic-kept" {
			t.Fatal("existing data changed", err)
		}
	})
	t.Run("DDL failure rolls back the complete schema", func(t *testing.T) {
		ctx, pool := bootstrapPostgresFixture(t)
		if err := bootstrapStandaloneDatabase(ctx, pool, standaloneBootstrapSQL+"\nSELECT synthetic_nonexistent_function();"); err == nil {
			t.Fatal("injected failure succeeded")
		}
		var objects int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema()`).Scan(&objects); err != nil || objects != 0 {
			t.Fatalf("DDL left partial objects: %d, %v", objects, err)
		}
		if err := initializeStandaloneDatabase(ctx, pool); err != nil {
			t.Fatal("retry after rollback failed", err)
		}
	})
	t.Run("active runtime prevents initialization", func(t *testing.T) {
		ctx, pool := bootstrapPostgresFixture(t)
		owner, err := acquireStandaloneOwner(ctx, pool)
		if err != nil {
			t.Fatal(err)
		}
		defer owner.Close(context.Background())
		if err := initializeStandaloneDatabase(ctx, pool); err == nil {
			t.Fatal("initializer ignored runtime ownership")
		}
	})
}
