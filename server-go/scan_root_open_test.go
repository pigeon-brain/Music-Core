package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestScanRootOpenDeadlineAndCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var opens scanRootOpens
		release := make(chan struct{})
		defer close(release)
		started := make(chan string, scanRootOpenLimit)
		results := make(chan error, scanRootOpenLimit)
		before := time.Now()
		for n := range scanRootOpenLimit {
			key := fmt.Sprintf("/synthetic/%d", n)
			go func() {
				_, err := opens.open(context.Background(), key, func() (*scanLocalRoot, error) {
					started <- key
					<-release
					return nil, nil
				})
				results <- err
			}()
		}
		for range scanRootOpenLimit {
			<-started
		}
		for range scanRootOpenLimit {
			if err := <-results; !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("root open returned %v", err)
			}
		}
		if elapsed := time.Since(before); elapsed != 2*time.Second {
			t.Fatalf("scan root open took %v", elapsed)
		}
		if keys, canOpen := opens.availability(); len(keys) != scanRootOpenLimit || canOpen {
			t.Fatalf("timed-out calls no longer hold all %d slots", scanRootOpenLimit)
		}
		for _, key := range []string{"/synthetic/0", "/other"} {
			_, err := opens.open(context.Background(), key, func() (*scanLocalRoot, error) {
				t.Error("an occupied open was started")
				return nil, nil
			})
			if err == nil {
				t.Fatal("occupied root was accepted")
			}
		}
	})
}

func TestScanRootOpenCancelledBeforeStart(t *testing.T) {
	var opens scanRootOpens
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if root, err := opens.open(ctx, "/synthetic", func() (*scanLocalRoot, error) {
		t.Error("cancelled request started a filesystem call")
		return nil, nil
	}); root != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request returned %v", err)
	}
	if keys, _ := opens.availability(); len(keys) != 0 {
		t.Fatal("cancelled request reserved a slot")
	}
}

func TestScanRootOpenHandoffOvertakenByDeadline(t *testing.T) {
	directory, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = directory.Close() })
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), scanRootOpenTimeout)
		defer cancel()
		result := make(chan scanRootOpenResult)
		delivered := make(chan struct{})
		go func() {
			deliverScanRootOpen(ctx, result, &scanLocalRoot{directory: directory}, nil)
			close(delivered)
		}()
		got := <-result
		<-ctx.Done()
		if root, err := got.take(ctx); root != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("deadline handed a root to the caller: %v", err)
		}
		<-delivered
		if _, err := directory.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("helper did not close rejected root: %v", err)
		}
	})
}

func TestScanRootOpenPostgresOtherLibraryProgressAndLateClose(t *testing.T) {
	binary := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if binary == "" {
		t.Skip("requires the actual Go metadata worker")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	otherRoot, otherDirectory := scanIntegrationRoot(t)
	const stalled = "00000000-0000-4000-8000-000000000234"
	const other = "00000000-0000-4000-8000-000000000235"
	s := newServer(pool, "synthetic-scan-owner-fixture", nil)
	s.metadata = newScanLocalMetadataRuntime(ctx, binary)
	t.Cleanup(s.metadata.close)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
VALUES($1,'Stalled synthetic',$2,$3,'not_scanned','{}'),($4,'Other synthetic',$5,$6,'not_scanned','{}')`, stalled, directory, root.identity, other, otherDirectory, otherRoot.identity)
	transcodeWriteWAV(t, filepath.Join(directory, "known.wav"))
	transcodeWriteWAV(t, filepath.Join(otherDirectory, "other.wav"))
	if report, err := s.scanLocalLibrary(ctx, stalled, "", scanOperation{}, nil); err != nil || report["added"] != 1 {
		t.Fatalf("seed scan: %v, %v", report, err)
	}
	snapshot := func() string {
		t.Helper()
		var value string
		err := pool.QueryRow(ctx, `SELECT jsonb_build_array(to_jsonb(l),coalesce(
 (SELECT jsonb_agg(to_jsonb(a) ORDER BY a.id) FROM file_assets a WHERE a.library_id=l.id),'[]'))::text
 FROM libraries l WHERE l.id=$1`, stalled).Scan(&value)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := snapshot()
	transcodeWriteWAV(t, filepath.Join(directory, "late.wav"))

	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	stalledOpen := make(chan struct{})
	late := make(chan *os.File, 1)
	s.scanRootOpens.openRoot = func(key string, probe func() (*scanLocalRoot, error)) (*scanLocalRoot, error) {
		if key != directory {
			return probe()
		}
		close(stalledOpen)
		<-release
		root, err := probe()
		if err == nil {
			late <- root.directory
		}
		return root, err
	}
	owner := scanJobsOwner(t, ctx, s, 5*time.Minute, false)
	stamp := time.Now().Add(time.Hour)
	first, err := owner.submitScan(ctx, "", stalled, false, scanOperation{}, scanScheduled, stamp)
	if err != nil {
		t.Fatal(err)
	}
	readJob := func(id string) scanJobData {
		t.Helper()
		row, err := scanJobRow(pool.QueryRow(ctx, `SELECT `+scanJobColumns+` FROM scan_jobs WHERE id=$1`, id))
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	wait := func(condition func() bool) {
		t.Helper()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for !condition() {
			select {
			case <-tick.C:
			case <-ctx.Done():
				t.Fatal("timed out waiting for scan fixture")
			}
		}
	}
	owner.start()
	select {
	case <-stalledOpen:
	case <-ctx.Done():
		t.Fatal("first root never started")
	}
	wait(func() bool { return readJob(first.ID).Status == "failed" })
	if failure := readJob(first.ID).Failure; failure == nil || failure.Code != scanTimeout {
		t.Fatalf("initial open failure: %#v", failure)
	}

	repeated, err := owner.submitScan(ctx, "", stalled, false, scanOperation{}, scanScheduled, stamp.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	second, err := owner.submit(ctx, "", other, false)
	if err != nil {
		t.Fatal(err)
	}
	wait(func() bool { return readJob(second.ID).Status == "complete" })
	if got := readJob(repeated.ID).Status; got != "queued" {
		t.Fatalf("same-root queued retry was claimed: %s", got)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	state, err := owner.autoScanState(ctx, tx, stalled, stamp.Add(2*time.Hour), scanScheduled)
	if commitErr := tx.Commit(ctx); commitErr != nil {
		t.Fatal(commitErr)
	}
	if err != nil || state.Status != "active" || state.ConsecutiveFailures != 1 {
		t.Fatalf("stalled root spent an additional failure: %+v, %v", state, err)
	}
	if got := snapshot(); got != before {
		t.Fatal("root timeout or unrelated scan changed the stalled catalog")
	}

	// Shutdown must not wait for the blocked storage call. Its late handle may
	// be closed later, but must never acquire publication ownership.
	stopped := make(chan struct{})
	go func() { owner.close(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("scan shutdown waited for the blocked open")
	}
	close(release)
	var descriptor *os.File
	select {
	case descriptor = <-late:
	case <-ctx.Done():
		t.Fatal("no late descriptor returned from the released open")
	}
	wait(func() bool {
		keys, _ := s.scanRootOpens.availability()
		return len(keys) == 0
	})
	if _, err := descriptor.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("late root handle leaked: %v", err)
	}
	if got := snapshot(); got != before {
		t.Fatal("late successful root open changed the catalog")
	}
}
