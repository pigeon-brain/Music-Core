package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestScanLocalFSActivityAndRejectedCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var opens scanRootOpens
		probe := func() (*scanLocalRoot, error) { return nil, nil }
		noDiscard := func(int) {}
		seen := 0
		fs, value, err := startScanLocalFS(context.Background(), &opens, "/moving", time.Second, 0, probe,
			func(_ context.Context, _ *scanLocalRoot, pulse func(int)) (int, error) {
				for i := 1; i <= 5; i++ {
					time.Sleep(750 * time.Millisecond)
					pulse(i)
				}
				return 5, nil
			}, noDiscard, func(value int) error { seen = value; return nil })
		if err != nil || value != 5 || seen < 4 {
			t.Fatalf("active scan stalled: %d progress %d error %v", value, seen, err)
		}
		fs.finish(context.Background())

		cleanupStarted := make(chan struct{})
		releaseCleanup := make(chan struct{})
		cleanupComplete := make(chan struct{})
		_, _, err = startScanLocalFS(context.Background(), &opens, "/stalled", time.Second, 0, probe,
			func(_ context.Context, _ *scanLocalRoot, pulse func(int)) (int, error) {
				time.Sleep(2 * time.Second)
				return 7, nil
			}, func(value int) {
				if value != 7 {
					t.Errorf("discarded wrong result %d", value)
				}
				close(cleanupStarted)
				<-releaseCleanup
				close(cleanupComplete)
			}, func(value int) error { t.Error("late progress"); return nil })
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("stalled scan returned %v", err)
		}
		<-cleanupStarted
		if keys, _ := opens.availability(); len(keys) != 1 || keys[0] != "/stalled" {
			t.Fatalf("stalled cleanup lost its lease: %v", keys)
		}
		close(releaseCleanup)
		<-cleanupComplete
		synctest.Wait()
		if keys, _ := opens.availability(); len(keys) != 0 {
			t.Fatalf("cleanup did not release lease: %v", keys)
		}
	})
}

func TestScanLocalFSCancelledCompletionRetainsCleanupOwnership(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var opens scanRootOpens
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		discarded := make(chan int, 1)
		fs, value, err := startScanLocalFS(ctx, &opens, "/cancelled", time.Second, 0,
			func() (*scanLocalRoot, error) { return nil, nil },
			func(_ context.Context, _ *scanLocalRoot, _ func(int)) (int, error) {
				cancel()
				return 7, nil
			}, func(result int) { discarded <- result }, func(int) error { return nil })
		if fs != nil || value != 0 || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled result was transferred: %d, %v", value, err)
		}
		if got := <-discarded; got != 7 {
			t.Fatalf("actor did not discard its completed result: %d", got)
		}
		synctest.Wait()
		if keys, _ := opens.availability(); len(keys) != 0 {
			t.Fatal("actor did not release cancelled root")
		}
	})
}

func TestScanLocalFSStaleActivityDoesNotRenewDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var opens scanRootOpens
		parentInProgress := make(chan struct{})
		fs, value, err := startScanLocalFS(context.Background(), &opens, "/stale", time.Second, 0,
			func() (*scanLocalRoot, error) { return nil, nil },
			func(_ context.Context, _ *scanLocalRoot, pulse func(int)) (int, error) {
				pulse(1)
				<-parentInProgress
				time.Sleep(2 * time.Second)
				pulse(2)
				return 2, nil
			}, func(int) {}, func(n int) error {
				if n == 1 {
					close(parentInProgress)
					time.Sleep(3 * time.Second)
				}
				return nil
			})
		if fs != nil || value != 0 || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("late completed result revived an expired deadline: %d, %v", value, err)
		}
	})
}

func TestScanLocalFSPostgresReadAndPublishStall(t *testing.T) {
	binary := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if binary == "" {
		t.Skip("requires the actual Go metadata worker")
	}
	for _, phase := range []string{"read", "first-validation", "final-validation"} {
		t.Run(phase, func(t *testing.T) {
			ctx, pool := bootstrapPostgresFixture(t)
			if err := initializeStandaloneDatabase(ctx, pool); err != nil {
				t.Fatal(err)
			}
			root, directory := scanIntegrationRoot(t)
			otherRoot, otherDirectory := scanIntegrationRoot(t)
			const stalled = "00000000-0000-4000-8000-000000000244"
			const other = "00000000-0000-4000-8000-000000000245"
			s := newServer(pool, "synthetic-scan-owner-fixture", nil)
			s.metadata = newScanLocalMetadataRuntime(ctx, binary)
			t.Cleanup(s.metadata.close)
			scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
VALUES($1,'Stalled synthetic',$2,$3,'not_scanned','{}'),($4,'Other synthetic',$5,$6,'not_scanned','{}')`, stalled, directory, root.identity, other, otherDirectory, otherRoot.identity)
			if err := os.Mkdir(filepath.Join(directory, "Target"), 0700); err != nil {
				t.Fatal(err)
			}
			transcodeWriteWAV(t, filepath.Join(directory, "Target", "known.wav"))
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
			transcodeWriteWAV(t, filepath.Join(directory, "Target", "late.wav"))
			started, release, resumed := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(unblock)
			gate := func(key string) {
				if key == directory {
					close(started)
					<-release
					close(resumed)
				}
			}
			operation := scanOperation{}
			if phase == "read" {
				s.scanRootOpens.readIdle = time.Second
				s.scanRootOpens.beforeRead = gate
			} else {
				validationCount := 0
				s.scanRootOpens.validation = func(key string, probe func() error) error {
					err := probe()
					if key == directory {
						validationCount++
						if (phase == "first-validation" && validationCount == 1) || (phase == "final-validation" && validationCount == 2) {
							gate(key)
						}
					}
					return err
				}
				operation.FolderPath = "Target"
			}
			owner := scanJobsOwner(t, ctx, s, 5*time.Minute, false)
			job, err := owner.submitOperation(ctx, "", stalled, false, operation)
			if err != nil {
				t.Fatal(err)
			}
			owner.start()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("fixture did not reach its filesystem gate")
			}

			assertLibraryLocked := func(want bool) {
				t.Helper()
				tx, err := pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(ctx)
				var id string
				err = tx.QueryRow(ctx, `SELECT id FROM libraries WHERE id=$1 FOR UPDATE NOWAIT`, stalled).Scan(&id)
				var postgres *pgconn.PgError
				if want {
					if !errors.As(err, &postgres) || postgres.Code != "55P03" {
						t.Fatalf("expected publication lock, got %v", err)
					}
				} else if err != nil {
					t.Fatalf("library row lock lingered: %v", err)
				}
			}
			assertLibraryLocked(phase != "read")
			second, err := owner.submit(ctx, "", other, false)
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
						t.Fatal("timed out waiting for worker")
					}
				}
			}
			wait(func() bool { return readJob(second.ID).Status == "complete" })
			first := readJob(job.ID)
			if first.Status != "failed" || first.Failure == nil || first.Failure.Code != scanTimeout {
				t.Fatalf("scan did not terminate as a timeout: %#v", first)
			}
			assertLibraryLocked(false)
			if got := snapshot(); got != before {
				t.Fatal("stalled scan changed the catalog")
			}
			owner.close()
			unblock()
			<-resumed
			wait(func() bool { keys, _ := s.scanRootOpens.availability(); return len(keys) == 0 })
			if got := snapshot(); got != before {
				t.Fatal("late filesystem result changed the catalog")
			}
		})
	}
}
