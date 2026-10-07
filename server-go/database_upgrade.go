package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Generated from the existing Alembic functions and actual PostgreSQL schemas.
// Runtime does not invoke Python or import a second revision storage model.
//
//go:embed schema/upgrade_manifest.json
var standaloneUpgradeManifest []byte

//go:embed schema/inspect.sql
var standaloneSchemaInspect string

type standaloneUpgradeStep struct {
	Revision   string `json:"revision"`
	Parent     string `json:"parent"`
	Source     string `json:"source"`
	SourceHash string `json:"source_sha256"`
	SQL        string `json:"sql"`
	SchemaHash string `json:"schema_sha256"`
	Backfill   bool   `json:"backfill"`
}
type standaloneUpgradeBundle struct {
	Head  string                  `json:"head"`
	Steps []standaloneUpgradeStep `json:"steps"`
}
type standaloneUpgradePlan struct {
	Current string   `json:"current_revision"`
	Target  string   `json:"target_revision"`
	Pending []string `json:"pending_revisions"`
	Applied bool     `json:"applied"`
}

func standaloneUpgradeBundleRead() (standaloneUpgradeBundle, error) {
	var b standaloneUpgradeBundle
	if e := json.Unmarshal(standaloneUpgradeManifest, &b); e != nil || b.Head != standaloneSchemaHead || len(b.Steps) == 0 {
		return b, errors.New("embedded database migration manifest is invalid")
	}
	previous := ""
	seen := map[string]bool{}
	for _, step := range b.Steps {
		if step.Revision == "" || seen[step.Revision] || step.Parent != previous || step.SQL == "" || len(step.SchemaHash) != 64 || len(step.SourceHash) != 64 || step.Backfill != (step.Revision == "c8b472b681fa") {
			return b, errors.New("embedded migration chain is invalid")
		}
		seen[step.Revision] = true
		previous = step.Revision
	}
	if previous != b.Head {
		return b, errors.New("embedded migration head is invalid")
	}
	return b, nil
}
func standaloneSchemaHash(ctx context.Context, tx pgx.Tx) (string, error) {
	rows, e := tx.Query(ctx, standaloneSchemaInspect)
	if e != nil {
		return "", e
	}
	defer rows.Close()
	hash := sha256.New()
	bytes := 0
	for rows.Next() {
		var item string
		if e = rows.Scan(&item); e != nil {
			return "", e
		}
		bytes += len(item) + 1
		if bytes > 1<<20 {
			return "", errors.New("database structural signature is too large")
		}
		_, _ = hash.Write([]byte(item + "\n"))
	}
	if e = rows.Err(); e != nil {
		return "", e
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
func upgradeStandaloneDatabase(ctx context.Context, pool *pgxpool.Pool, apply bool) (standaloneUpgradePlan, error) {
	b, e := standaloneUpgradeBundleRead()
	if e != nil {
		return standaloneUpgradePlan{}, e
	}
	return upgradeStandaloneDatabaseWith(ctx, pool, apply, b)
}
func upgradeStandaloneDatabaseWith(parent context.Context, pool *pgxpool.Pool, apply bool, b standaloneUpgradeBundle) (plan standaloneUpgradePlan, err error) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Minute)
	defer cancel()
	plan = standaloneUpgradePlan{Target: b.Head, Pending: []string{}}
	options := pgx.TxOptions{}
	if !apply {
		options = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	}
	tx, e := pool.BeginTx(ctx, options)
	if e != nil {
		return plan, errors.New("database migration connection failed")
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		_ = tx.Rollback(cleanup)
	}()
	var owned bool
	if e = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(714260102)`).Scan(&owned); e != nil || !owned {
		return plan, errors.New("database is owned by another Go process; migration refused")
	}
	if _, e = tx.Exec(ctx, `SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='10min'`); e != nil {
		return plan, errors.New("database migration timeout setup failed")
	}
	var schema *string
	if e = tx.QueryRow(ctx, `SELECT current_schema()`).Scan(&schema); e != nil || schema == nil {
		return plan, errors.New("database schema is unavailable")
	}
	namespace := pgx.Identifier{*schema}.Sanitize()
	// Stabilize the complete existing table set before reading the marker/signature.
	// DML blockers time out; no revision is published before all work succeeds.
	rows, e := tx.Query(ctx, `SELECT relname FROM pg_class WHERE relnamespace=(SELECT oid FROM pg_namespace WHERE nspname=$1) AND relkind IN ('r','p') ORDER BY relname`, *schema)
	if e != nil {
		return plan, errors.New("database migration inspection failed")
	}
	tables := []string{}
	for rows.Next() {
		var name string
		if e = rows.Scan(&name); e != nil {
			break
		}
		tables = append(tables, pgx.Identifier{*schema, name}.Sanitize())
		if len(tables) > 100 {
			e = errors.New("unsupported table set")
			break
		}
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil || len(tables) == 0 {
		return plan, errors.New("database migration requires an initialized, supported Alembic schema")
	}
	if apply {
		if _, e = tx.Exec(ctx, `LOCK TABLE `+strings.Join(tables, ",")+` IN SHARE ROW EXCLUSIVE MODE`); e != nil {
			return plan, errors.New("database migration table lock failed; no changes applied")
		}
	}
	var count int
	if e = tx.QueryRow(ctx, `SELECT count(*),coalesce(min(version_num),'') FROM `+namespace+`.alembic_version`).Scan(&count, &plan.Current); e != nil || count != 1 {
		return plan, errBootstrapRevision
	}
	index := -1
	for i, step := range b.Steps {
		if step.Revision == plan.Current {
			index = i
			break
		}
	}
	if index < 0 {
		return plan, errBootstrapRevision
	}
	actual, e := standaloneSchemaHash(ctx, tx)
	if e != nil || actual != b.Steps[index].SchemaHash {
		return plan, errors.New("database structural signature does not match its known revision; no changes applied")
	}
	for _, step := range b.Steps[index+1:] {
		plan.Pending = append(plan.Pending, step.Revision)
	}
	if !apply {
		return plan, nil
	} // Read-only plan rolls back its local transaction settings.
	for _, step := range b.Steps[index+1:] {
		// Offline SQL uses unqualified identifiers from the original migrations.
		// Lock and execute only in the quoted, already inspected current schema.
		if _, e = tx.Exec(ctx, `SET LOCAL search_path TO `+namespace); e != nil {
			return plan, errors.New("database migration namespace setup failed")
		}
		if _, e = tx.Exec(ctx, step.SQL); e != nil {
			return plan, fmt.Errorf("database migration %s failed; transaction rolled back", step.Revision)
		}
		if step.Backfill {
			if e = standaloneBackfillImportReceipts(ctx, tx); e != nil {
				return plan, fmt.Errorf("database migration %s receipt backfill failed; transaction rolled back", step.Revision)
			}
		}
		changed, e := tx.Exec(ctx, `UPDATE `+namespace+`.alembic_version SET version_num=$1 WHERE version_num=$2`, step.Revision, step.Parent)
		if e != nil || changed.RowsAffected() != 1 {
			return plan, errors.New("database migration revision changed; transaction rolled back")
		}
		actual, e = standaloneSchemaHash(ctx, tx)
		if e != nil || actual != step.SchemaHash {
			return plan, fmt.Errorf("database migration %s structural verification failed; transaction rolled back", step.Revision)
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return plan, errors.New("database migration commit failed")
	}
	plan.Applied = true
	return plan, nil
}

// Preserve the original data migration's latest-by-created receipt selection,
// missing-library skip, MusicBee source prefix, result overlay and inferred time.
// Row iteration streams; receipt count and retained bytes have explicit bounds.
func standaloneBackfillImportReceipts(ctx context.Context, tx pgx.Tx) error {
	type key struct{ User, Library, Service string }
	type value struct {
		Stamp   string
		Summary []byte
	}
	latest := map[key]value{}
	bytes := 0
	// pgx cannot execute another query until these rows are closed.
	libraries := map[string]bool{}
	librows, e := tx.Query(ctx, `SELECT id FROM libraries`)
	if e != nil {
		return e
	}
	for librows.Next() {
		var id string
		if e = librows.Scan(&id); e != nil {
			break
		}
		libraries[id] = true
		if len(libraries) > 100000 {
			e = errors.New("receipt library limit exceeded")
			break
		}
	}
	if e == nil {
		e = librows.Err()
	}
	librows.Close()
	if e != nil {
		return e
	}
	rows, e := tx.Query(ctx, `SELECT user_id,created_at,snapshot,result FROM state_imports WHERE status='applied' ORDER BY created_at`)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var user, stamp string
		var snapshotRaw, resultRaw []byte
		if e = rows.Scan(&user, &stamp, &snapshotRaw, &resultRaw); e != nil {
			return e
		}
		if len(snapshotRaw) > 8<<20 || len(resultRaw) > 8<<20 {
			return errors.New("receipt source row limit exceeded")
		}
		var snapshot map[string]any
		if e = tracksDecode(snapshotRaw, &snapshot); e != nil || snapshot == nil {
			return errors.New("invalid receipt snapshot")
		}
		library, ok := snapshot["library_id"].(string)
		switch snapshot["library_id"].(type) {
		case []any, map[string]any:
			return errors.New("invalid receipt library key")
		}
		if !ok || !libraries[library] {
			continue
		}
		source := ""
		if v, exists := snapshot["source"]; exists {
			source, ok = v.(string)
			if !ok {
				return errors.New("invalid receipt source")
			}
		}
		service := "navidrome"
		if strings.HasPrefix(source, "MusicBee") {
			service = "musicbee"
		}
		summary := map[string]any{}
		var decoded any
		if len(resultRaw) > 0 {
			if e = tracksDecode(resultRaw, &decoded); e != nil {
				return e
			}
			if tracksTruth(decoded) {
				summary, ok = decoded.(map[string]any)
				if !ok {
					return errors.New("invalid receipt result")
				}
			}
		}
		summary["estimated_time"] = true
		raw, e := json.Marshal(summary)
		if e != nil {
			return e
		}
		k := key{user, library, service}
		_, existing := latest[k]
		if old, ok := latest[k]; ok {
			bytes -= len(old.Summary) + len(old.Stamp)
		} else {
			bytes += len(user) + len(library) + len(service) + 128
		}
		bytes += len(raw) + len(stamp)
		if !existing && len(latest) >= 100000 || bytes > 32<<20 {
			return errors.New("receipt retained data limit exceeded")
		}
		latest[k] = value{stamp, raw}
	}
	if e = rows.Err(); e != nil {
		return e
	}
	rows.Close()
	for k, v := range latest {
		if _, e = tx.Exec(ctx, `INSERT INTO state_import_receipts(user_id,library_id,service,imported_at,summary) VALUES($1,$2,$3,$4,$5::json)`, k.User, k.Library, k.Service, v.Stamp, string(v.Summary)); e != nil {
			return e
		}
	}
	return nil
}
