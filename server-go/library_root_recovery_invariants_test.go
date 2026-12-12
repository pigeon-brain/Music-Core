//go:build linux || windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRootRecoveryPostgresPreservesIdentityAndRejectsStaleProof(t *testing.T) {
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	oldRoot, directory := scanIntegrationRoot(t)
	oldRoot.close()
	const (
		library   = "00000000-0000-4000-8000-000000000901"
		release   = "00000000-0000-4000-8000-000000000902"
		recording = "00000000-0000-4000-8000-000000000903"
		track     = "00000000-0000-4000-8000-000000000904"
		asset     = "00000000-0000-4000-8000-000000000905"
		session   = "00000000-0000-4000-8000-000000000906"
		token     = "synthetic-root-recovery-admin"
		filename  = "synthetic.wav"
	)
	path := filepath.Join(directory, filename)
	transcodeWriteWAV(t, path)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(content)
	oldTime := time.Unix(1700000000, 0)
	if err = os.Chtimes(path, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	size, mtime := scanLocalStat(fileInfo)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report,catalog_revision)
		VALUES($1,'Synthetic',$2,$3,'unavailable','{}',7)`, library, directory, oldRoot.identity)
	scanJobsSQL(t, ctx, pool, `INSERT INTO recordings VALUES($1)`, recording)
	scanJobsSQL(t, ctx, pool, `INSERT INTO releases(id,library_id,grouping_key,title)
		VALUES($1,$2,'root-recovery','Synthetic')`, release, library)
	scanJobsSQL(t, ctx, pool, `INSERT INTO release_tracks(id,release_id,recording_id) VALUES($1,$2,$3)`, track, release, recording)
	scanJobsSQL(t, ctx, pool, `INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,
		status,tags,raw_tags,search_text,added_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,'available','{"title":"Synthetic"}','{}','synthetic','2024-01-01')`,
		asset, library, track, filename, size, mtime, hex.EncodeToString(digest[:]))
	scanJobsSQL(t, ctx, pool, `INSERT INTO core_user_state VALUES('synthetic-owner',$1,'{"favorite":true}',1)`, recording)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	queue := playbackNewRow(session, "synthetic-owner", "Synthetic queue", "synthetic-playback", time.Now())
	queue["queue"] = []map[string]any{
		{"id": "first-occurrence", "asset_id": asset},
		{"id": "second-occurrence", "asset_id": asset},
	}
	queue["current_entry_id"] = "second-occurrence"
	queue["desired_position"] = 0.4
	if err = playbackInsertSession(ctx, tx, queue); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	type snapshot struct {
		identity, status, mtime, asset, favorite, queue string
		revision, queueVersion                          int
	}
	readState := func() snapshot {
		t.Helper()
		var state snapshot
		err := pool.QueryRow(ctx, `SELECT l.root_identity,l.status,l.catalog_revision,f.mtime_ns,
			(to_jsonb(f)-'mtime_ns')::text,to_jsonb(u)::text,
			p.queue_version,jsonb_build_array(p.queue,p.current_entry_id,p.desired_position)::text
			FROM libraries l JOIN file_assets f ON f.library_id=l.id
			JOIN core_user_state u ON u.recording_id=$2
			CROSS JOIN playback_sessions p WHERE l.id=$1 AND p.id=$3`, library, recording, session).
			Scan(&state.identity, &state.status, &state.revision, &state.mtime, &state.asset, &state.favorite, &state.queueVersion, &state.queue)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	before := readState()
	if err = os.Rename(directory, filepath.Join(t.TempDir(), "old")); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}

	s := newServer(pool, token, nil)
	s.metadata = newScanLocalMetadataRuntime(ctx, "")
	t.Cleanup(s.metadata.close)
	s.lifecycle = &standaloneLifecycle{config: standaloneSettings{allowedRoots: []string{filepath.Dir(directory)}}}
	owner := scanJobsOwner(t, ctx, s, 0, false)
	reconcile := make(chan struct{})
	execute := owner.execute
	owner.execute = func(ctx context.Context, library, job string, progress func(map[string]any) error) (map[string]any, error) {
		select {
		case <-reconcile:
			return execute(ctx, library, job, progress)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	owner.start()
	const admin = "Bearer " + token
	endpoint := "/api/libraries/" + library + "/root-recovery"
	verify := func() (string, string) {
		t.Helper()
		job := artistEditHTTP(t, s, "POST", endpoint, admin, map[string]any{}, 202)
		id := job["id"].(string)
		final := scanJobsWaitTerminal(t, ctx, s, id)
		proof, _ := final.Progress["proof"].(string)
		if final.Status != "complete" || final.Progress["eligible"] != true || len(proof) != 64 {
			t.Fatalf("matching replacement was not verified: %#v", final)
		}
		return id, proof
	}

	oldVerification, oldProof := verify()
	if got := readState(); got != before {
		t.Fatal("verification changed durable catalog or user state")
	}
	// Even unchanged bytes need a new proof if the verified file metadata changed.
	changedTime := oldTime.Add(time.Hour)
	if err = os.Chtimes(path, changedTime, changedTime); err != nil {
		t.Fatal(err)
	}
	stale := artistEditHTTP(t, s, "POST", endpoint, admin, map[string]any{"verification_id": oldVerification}, 202)
	staleID := stale["id"].(string)
	if result := scanJobsWaitTerminal(t, ctx, s, staleID); result.Status != "failed" {
		t.Fatalf("stale proof was not refused: %#v", result)
	}
	staleJob := artistEditHTTP(t, s, "GET", "/api/scans/"+staleID, admin, nil, 200)
	failure, _ := staleJob["failure"].(map[string]any)
	if failure["code"] != "source_changed" {
		t.Fatalf("stale proof failed for the wrong reason: %#v", staleJob)
	}
	if got := readState(); got != before {
		t.Fatal("rejected root recovery modified durable state")
	}
	var active int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM scan_jobs WHERE library_id=$1 AND status IN ('queued','running')`, library).Scan(&active); err != nil || active != 0 {
		t.Fatalf("rejected proof scheduled reconciliation: active=%d, error=%v", active, err)
	}

	freshVerification, freshProof := verify()
	if freshProof == oldProof {
		t.Fatal("changed file metadata reused its old proof")
	}
	replacement, newIdentity, _, err := standaloneRegistrationRoot(directory, directory)
	if err != nil {
		t.Fatal(err)
	}
	replacement.Close()
	if newIdentity == before.identity {
		t.Fatal("fixture did not create a distinct replacement root")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	_, replacementMtime := scanLocalStat(info)
	if replacementMtime == before.mtime {
		t.Fatal("fixture did not change the file modification time")
	}
	applied := artistEditHTTP(t, s, "POST", endpoint, admin, map[string]any{"verification_id": freshVerification}, 202)
	result := scanJobsWaitTerminal(t, ctx, s, applied["id"].(string))
	followUp, _ := result.Progress["follow_up_scan_id"].(string)
	if result.Status != "complete" || result.Progress["eligible"] != true || result.Progress["applied"] != true || followUp == "" {
		t.Fatalf("fresh matching root proof was not applied with reconciliation: %#v", result)
	}
	expected := before
	expected.identity = newIdentity
	expected.revision++
	expected.mtime = replacementMtime
	if got := readState(); got != expected {
		t.Fatal("root apply changed more than root identity, catalog revision and file mtime")
	}
	queued := scanJobsReadRow(t, ctx, s, followUp)
	if queued.Status != "queued" && queued.Status != "running" {
		t.Fatalf("reconciliation was not queued for the restored root: %#v", queued)
	}
	close(reconcile)
	scanned := scanJobsWaitTerminal(t, ctx, s, followUp)
	if scanned.Status != "complete" {
		t.Fatalf("automatic reconciliation did not complete: %#v", scanned)
	}
	restored := readState()
	if restored.status != "complete" || restored.identity != expected.identity || restored.mtime != expected.mtime ||
		restored.asset != expected.asset || restored.favorite != expected.favorite || restored.queue != expected.queue ||
		restored.queueVersion <= expected.queueVersion {
		t.Fatalf("reconciliation did not restore availability and refresh the queue without changing its contents: status=%s", restored.status)
	}
}
