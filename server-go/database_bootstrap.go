package main

import (
	"context"
	_ "embed"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const standaloneSchemaHead = "47d50e6e39a1"
const desktopSnapshotSchema = "c81925a30f62"

// This is the existing Alembic PostgreSQL schema, not a new storage model.
// Keep the original revision marker so Python rollback tools can inspect it.
//
//go:embed schema/bootstrap_c81925a30f62.sql
var standaloneBootstrapSQL string

var errBootstrapNonempty = errors.New("database schema is not empty; initialization did not change it")
var errBootstrapRevision = errors.New("database revision is unsupported by this operation; inspect with -database-plan or the existing migration tools")

func initializeStandaloneDatabase(ctx context.Context, pool *pgxpool.Pool) error {
	bundle, err := standaloneUpgradeBundleRead()
	if err != nil {
		return err
	}
	// Build from the immutable desktop export snapshot and replay its
	// additive successors inside the same initialization transaction.
	for i, step := range bundle.Steps {
		if step.Revision != desktopSnapshotSchema {
			continue
		}
		var upgrades []string
		for _, successor := range bundle.Steps[i+1:] {
			if successor.Backfill {
				return errors.New("bootstrap requires a new snapshot after a data migration")
			}
			upgrades = append(upgrades, successor.SQL)
		}
		return bootstrapStandaloneDatabase(ctx, pool, standaloneBootstrapSQL, upgrades...)
	}
	return errBootstrapRevision
}

// Advisory ownership is shared with the runtime. Initialization never runs
// automatically during startup and refuses a running Go owner or unknown schema.
// The transaction covers every DDL statement and the revision marker.
func bootstrapStandaloneDatabase(ctx context.Context, pool *pgxpool.Pool, bootstrapSQL string, upgradeSQL ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return errors.New("database initialization connection failed")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	if err = requireDatabaseUTF8(ctx, tx); err != nil {
		return err
	}
	var owned bool
	if err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(714260102)`).Scan(&owned); err != nil || !owned {
		return errors.New("database is owned by another Go process; initialization refused")
	}
	var schema *string
	if err = tx.QueryRow(ctx, `SELECT current_schema()`).Scan(&schema); err != nil || schema == nil {
		return errors.New("database schema is unavailable")
	}
	namespace := pgx.Identifier{*schema}.Sanitize()
	var versionExists bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=$1 AND c.relname='alembic_version' AND c.relkind='r')`, *schema).Scan(&versionExists); err != nil {
		return errors.New("database schema inspection failed")
	}
	if versionExists {
		var count int
		var revision string
		if err = tx.QueryRow(ctx, "SELECT count(*),coalesce(min(version_num),'') FROM "+namespace+".alembic_version").Scan(&count, &revision); err != nil || count != 1 || revision != standaloneSchemaHead {
			return errBootstrapRevision
		}
		// A matching marker alone must not bless an incomplete database. Resolve
		// the required runtime columns under the same schema before reporting ready.
		readySQL := `SELECT l.id,l.root,l.root_identity,l.catalog_revision,
   t.digest,t.user_id,t.library_ids,t.revoked,
   p.id,p.output_id,p.output_generation,p.queue,p.auto_dj,
   j.id,j.status,j.progress,q.operation,q.source_fingerprint,q.retry_of,q.initiator,
   r.library_id,r.kind,r.credential,r.generation,
   a.id,a.tags,a.raw_tags,a.content_hash,ar.literal_names,ar.version,
   d.command_id,d.owner_id,d.provider_key,d.failure_version,d.state,d.reason,d.task_id,d.created_at,d.checked_at
	   FROM public.libraries l,public.api_tokens t,public.playback_sessions p,public.scan_jobs j,public.scan_job_requests q,public.remote_sources r,public.file_assets a,public.library_artist_rules ar,public.analysis_retry_receipts d LIMIT 0`
		if _, err = tx.Exec(ctx, strings.ReplaceAll(readySQL, "public.", namespace+".")); err != nil {
			return errors.New("database revision marker exists but runtime schema is incomplete")
		}
		if err = tx.Commit(ctx); err != nil {
			return errors.New("database revision check commit failed")
		}
		return nil
	}
	var nonempty bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=$1)
  OR EXISTS(SELECT 1 FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname=$1)
  OR EXISTS(SELECT 1 FROM pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid=t.typnamespace WHERE n.nspname=$1 AND t.typtype IN ('e','d'))`, *schema).Scan(&nonempty); err != nil {
		return errors.New("database schema inspection failed")
	}
	if nonempty {
		return errBootstrapNonempty
	}
	// Identifiers come from PostgreSQL and are quoted by pgx. The snapshot uses
	// explicit public qualification everywhere; only its namespace is substituted.
	sql := strings.ReplaceAll(bootstrapSQL, "public.", namespace+".")
	if _, err = tx.Exec(ctx, sql); err != nil {
		return errors.New("database schema initialization failed; transaction rolled back")
	}
	if len(upgradeSQL) != 0 {
		if _, err = tx.Exec(ctx, "SET LOCAL search_path TO "+namespace); err != nil {
			return errors.New("database initialization namespace setup failed")
		}
		for _, sql := range upgradeSQL {
			if _, err = tx.Exec(ctx, sql); err != nil {
				return errors.New("database revision initialization failed; transaction rolled back")
			}
		}
	}
	if _, err = tx.Exec(ctx, "INSERT INTO "+namespace+".alembic_version(version_num) VALUES($1)", standaloneSchemaHead); err != nil {
		return errors.New("database revision initialization failed; transaction rolled back")
	}
	if err = tx.Commit(ctx); err != nil {
		return errors.New("database initialization commit failed")
	}
	return nil
}
