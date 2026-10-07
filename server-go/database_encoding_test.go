package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDatabaseSQLASCIIRefusedWithoutChangingSchema(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_ENCODING_ASCII_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable SQL_ASCII MUSIC_GO_ENCODING_ASCII_TEST_DSN")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(config.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires a disposable database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var encoding string
	if err = pool.QueryRow(ctx, "SHOW server_encoding").Scan(&encoding); err != nil || encoding != "SQL_ASCII" {
		t.Fatal("requires an actual SQL_ASCII database", err)
	}
	id, err := documentID()
	if err != nil {
		t.Fatal(err)
	}
	schema := "encoding_" + strings.ReplaceAll(id, "-", "")
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err = pool.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DROP SCHEMA "+quoted+" CASCADE")
	config.ConnConfig.RuntimeParams["search_path"] = schema
	scoped, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer scoped.Close()
	raw := `{"title":"\ud55c\uae00 / \u65e5\u672c / \ud83c\udfb5"}`
	if _, err = scoped.Exec(ctx, "CREATE TABLE preserved(value json)"); err != nil {
		t.Fatal(err)
	}
	if _, err = scoped.Exec(ctx, "INSERT INTO preserved VALUES($1::json)", raw); err != nil {
		t.Fatal(err)
	}
	var before string
	if err = scoped.QueryRow(ctx, "SELECT value::text FROM preserved").Scan(&before); err != nil {
		t.Fatal(err)
	}
	_, err = scoped.Exec(ctx, "SELECT value::jsonb FROM preserved")
	var pgerr *pgconn.PgError
	if !errors.As(err, &pgerr) || pgerr.Code != "22P05" {
		t.Fatal("did not reproduce the original Unicode conversion failure", err)
	}
	if err = initializeStandaloneDatabase(ctx, scoped); !errors.Is(err, errDatabaseEncoding) {
		t.Fatal("initialization did not explain encoding", err)
	}
	if err = standaloneDatabaseReady(ctx, scoped); !errors.Is(err, errDatabaseEncoding) {
		t.Fatal("startup did not explain encoding", err)
	}
	var count int
	var after string
	if err = scoped.QueryRow(ctx, "SELECT count(*) FROM pg_tables WHERE schemaname=current_schema()").Scan(&count); err != nil || count != 1 {
		t.Fatal("encoding refusal changed schema", count, err)
	}
	if err = scoped.QueryRow(ctx, "SELECT value::text FROM preserved").Scan(&after); err != nil || before != after {
		t.Fatal("encoding refusal changed original JSON", err)
	}
}

func TestDatabaseUTF8AcceptsEscapedUnicode(t *testing.T) {
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := standaloneDatabaseReady(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var title string
	if err := pool.QueryRow(ctx, `SELECT '{"title":"\ud55c\uae00 / \u65e5\u672c / \ud83c\udfb5"}'::jsonb->>'title'`).Scan(&title); err != nil || title != "한글 / 日本 / 🎵" {
		t.Fatal("UTF8 escaped JSON failed", title, err)
	}
}
