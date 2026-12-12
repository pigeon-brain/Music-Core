package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const scanJobsRuntimeAdmin = "synthetic-admin-token"
const scanJobsRuntimeReader = "synthetic-reader-token"

// Worker and advisory-owner connections require shared tables, so temporary
// tables on a single session cannot exercise this runtime. Every connection
// uses this test's unique schema in an explicitly disposable database.
func scanJobsPostgresFixture(t *testing.T) (context.Context, *server, scanJobsContractFixture) {
	t.Helper()
	dsn := os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("scan jobs fixtures require a musiccore_go_probe_ disposable database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	base, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
	if err != nil {
		t.Fatalf("disposable fixture connection failed: %T", err)
	}
	identifier, err := documentID()
	if err != nil {
		t.Fatal(err)
	}
	schema := "scan_jobs_contract_" + strings.ReplaceAll(identifier, "-", "")
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err = base.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		_ = base.Close(context.Background())
		t.Fatalf("disposable schema creation failed: %T", err)
	}
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if _, err := base.Exec(cleanupCtx, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Errorf("disposable scan schema cleanup failed: %T", err)
		}
		_ = base.Close(cleanupCtx)
	})
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "2000"
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = "1500"
	cfg.MaxConns, cfg.MinConns = 8, 0
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("disposable fixture pool failed: %T", err)
	}
	t.Cleanup(pool.Close)
	_, err = pool.Exec(ctx, `CREATE TABLE libraries (
 id varchar PRIMARY KEY,name varchar NOT NULL DEFAULT 'Synthetic',root text NOT NULL DEFAULT 'synthetic:',
 root_identity text NOT NULL DEFAULT 'synthetic',status varchar NOT NULL DEFAULT 'not_scanned',
 last_scan varchar,scan_report jsonb NOT NULL DEFAULT '{}',catalog_revision bigint NOT NULL DEFAULT 1);
CREATE TABLE remote_sources (
 library_id varchar PRIMARY KEY REFERENCES libraries(id),kind varchar NOT NULL,
 url text NOT NULL DEFAULT 'https://source.invalid',username varchar NOT NULL DEFAULT 'synthetic',
 credential text NOT NULL DEFAULT 'synthetic',enabled boolean NOT NULL DEFAULT true,generation bigint NOT NULL DEFAULT 1);
CREATE TABLE api_tokens(digest varchar PRIMARY KEY,user_id varchar NOT NULL,library_ids jsonb NOT NULL,revoked boolean NOT NULL DEFAULT false);
CREATE TABLE scan_jobs(id varchar PRIMARY KEY,library_id varchar NOT NULL REFERENCES libraries(id),
 status varchar NOT NULL DEFAULT 'queued',created_at varchar NOT NULL,finished_at varchar,
 progress jsonb NOT NULL DEFAULT '{}',error text);
CREATE TABLE scan_job_requests(job_id varchar PRIMARY KEY REFERENCES scan_jobs(id) ON DELETE CASCADE,operation json NOT NULL,source_fingerprint varchar NOT NULL,initiator varchar,retry_of varchar UNIQUE REFERENCES scan_jobs(id));`)
	if err != nil {
		t.Fatalf("disposable fixture tables failed: %T", err)
	}
	f := loadScanJobsContracts(t)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id) VALUES($1),($2)`, f.LibraryID, f.SecondLibraryID)
	scanJobsSQL(t, ctx, pool, `INSERT INTO remote_sources(library_id,kind) VALUES($1,'navidrome')`, f.LibraryID)
	digest := sha256.Sum256([]byte(scanJobsRuntimeReader))
	scanJobsSQL(t, ctx, pool, `INSERT INTO api_tokens(digest,user_id,library_ids) VALUES($1,'reader',$2)`,
		hex.EncodeToString(digest[:]), []string{f.LibraryID})
	upstream, _ := url.Parse("http://source.invalid")
	s := newServer(pool, scanJobsRuntimeAdmin, upstream)
	return ctx, s, f
}

func scanJobsSQL(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(ctx, query, args...); err != nil {
		t.Fatalf("synthetic scan SQL failed: %T", err)
	}
}

func scanJobsSeedRow(t *testing.T, ctx context.Context, s *server, row scanJobContractData) {
	t.Helper()
	progress, err := json.Marshal(row.Progress)
	if err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO scan_jobs(id,library_id,status,created_at,finished_at,progress,error) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		row.ID, row.LibraryID, row.Status, row.CreatedAt, row.FinishedAt, progress, row.Error)
}

func scanJobsOwner(t *testing.T, ctx context.Context, s *server, interval time.Duration, startup bool) *scanJobsRuntime {
	t.Helper()
	owner, err := newScanJobsRuntime(ctx, s, interval, startup)
	if err != nil {
		t.Fatalf("synthetic scan owner startup failed: %T", err)
	}
	t.Cleanup(owner.close)
	s.scans = owner
	return owner
}

func scanJobsReadRow(t *testing.T, ctx context.Context, s *server, id string) scanJobContractData {
	t.Helper()
	job, err := scanJobRow(s.pool.QueryRow(ctx, `SELECT `+scanJobColumns+` FROM scan_jobs WHERE id=$1`, id))
	if err != nil {
		t.Fatalf("durable scan row read failed: %T", err)
	}
	encoded, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	var result scanJobContractData
	if err = json.Unmarshal(encoded, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func scanJobsWait(t *testing.T, channel <-chan struct{}) {
	t.Helper()
	select {
	case <-channel:
	case <-time.After(3 * time.Second):
		t.Fatal("controlled scan worker did not signal within three seconds")
	}
}

// Only completion persistence lacks a callback. Bound this observation by a
// short deadline; worker interleaving itself uses explicit channels.
func scanJobsWaitTerminal(t *testing.T, ctx context.Context, s *server, id string) scanJobContractData {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		row := scanJobsReadRow(t, ctx, s, id)
		if row.Status != "queued" && row.Status != "running" {
			return row
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("scan job remained %s beyond bounded completion deadline", row.Status)
		}
	}
}

func TestScanJobsPostgresActualAPIContracts(t *testing.T) {
	ctx, s, f := scanJobsPostgresFixture(t)
	owner := scanJobsOwner(t, ctx, s, 0, false) // Leave worker stopped to observe durable async submission.
	var submitted scanJobContractData
	for _, c := range f.API.Cases {
		t.Run(c.Name, func(t *testing.T) {
			if c.Name == "list newest 50 of 55" {
				scanJobsSQL(t, ctx, s.pool, `DELETE FROM scan_jobs`)
				var rows []scanJobContractData
				if err := json.Unmarshal(c.JSON, &rows); err != nil {
					t.Fatal(err)
				}
				for _, row := range rows {
					scanJobsSeedRow(t, ctx, s, row)
				}
				base, _ := time.Parse(time.RFC3339Nano, f.Stamp)
				for i := 0; i < 5; i++ {
					scanJobsSeedRow(t, ctx, s, scanJobContractData{ID: fmt.Sprintf("old-%d", i), LibraryID: f.LibraryID,
						Status: "complete", CreatedAt: base.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano),
						FinishedAt: &f.Finish, Progress: map[string]any{"added": i}})
				}
			}
			path := c.URL
			if c.Name == "job get" {
				path = "/api/scans/" + submitted.ID
			}
			request := httptest.NewRequest(c.Method, path, nil).WithContext(ctx)
			switch c.Actor {
			case "bad format":
				request.Header.Set("Authorization", "Basic synthetic")
			case "invalid token":
				request.Header.Set("Authorization", "Bearer synthetic-invalid")
			case "reader forbidden":
				request.Header.Set("Authorization", "Bearer "+scanJobsRuntimeReader)
			case "admin":
				request.Header.Set("Authorization", "Bearer "+scanJobsRuntimeAdmin)
			}
			response := httptest.NewRecorder()
			s.ServeHTTP(response, request)
			if response.Code != c.Status {
				t.Fatalf("actual API HTTP status=%d want=%d", response.Code, c.Status)
			}
			var actual, expected any
			if json.Unmarshal(response.Body.Bytes(), &actual) != nil || json.Unmarshal(c.JSON, &expected) != nil {
				t.Fatal("API JSON decoding failed")
			}
			if c.Status == 202 || c.Name == "job get" {
				var row scanJobContractData
				if err := json.Unmarshal(response.Body.Bytes(), &row); err != nil {
					t.Fatal(err)
				}
				if _, err := time.Parse(time.RFC3339Nano, row.CreatedAt); err != nil {
					t.Fatal("async job timestamp is invalid")
				}
				if submitted.ID == "" {
					submitted = row
				} else if !reflect.DeepEqual(row, submitted) {
					t.Fatal("async duplicate/get changed durable job")
				}
				got, want := actual.(map[string]any), expected.(map[string]any)
				got["id"], got["created_at"] = want["id"], want["created_at"]
				if c.Name == "job get" {
					if !reflect.DeepEqual(got["operation"], map[string]any{"kind": "full"}) {
						t.Fatal("new scan operation was not retained")
					}
					delete(got, "operation")
				}
			}
			if !reflect.DeepEqual(actual, expected) {
				t.Fatalf("API response differs from actual Python fixture: got=%#v want=%#v", actual, expected)
			}
		})
	}
	// Running jobs are deduplicated with the same 202 response as queued jobs.
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM scan_jobs`)
	row, err := owner.submit(ctx, "Bearer "+scanJobsRuntimeAdmin, f.LibraryID, true)
	if err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, s.pool, `UPDATE scan_jobs SET status='running' WHERE id=$1`, row.ID)
	request := httptest.NewRequest("POST", "/api/libraries/"+f.LibraryID+"/scans", nil).WithContext(ctx)
	request.Header.Set("Authorization", "Bearer "+scanJobsRuntimeAdmin)
	response := httptest.NewRecorder()
	s.ServeHTTP(response, request)
	var repeated scanJobData
	if json.Unmarshal(response.Body.Bytes(), &repeated) != nil || response.Code != 202 || repeated.ID != row.ID || repeated.Status != "running" {
		t.Fatal("running async dedup changed")
	}
	local := httptest.NewRecorder()
	request = httptest.NewRequest("POST", "/api/libraries/"+f.SecondLibraryID+"/scans", nil).WithContext(ctx)
	request.Header.Set("Authorization", "Bearer "+scanJobsRuntimeAdmin)
	if s.serveScanJobs(local, request) {
		t.Fatal("local scans must remain in compatibility scope during remote-only migration")
	}
	for _, id := range []string{f.LibraryID, f.SecondLibraryID} {
		path := "/api/libraries/" + id + "/verify-scan"
		artistEditHTTP(t, s, "POST", path, "Bearer "+scanJobsRuntimeReader, nil, 403)
		artistEditHTTP(t, s, "POST", path, "Bearer "+scanJobsRuntimeAdmin, nil, 409)
	}
}

func TestScanJobsPostgresConcurrentSubmission(t *testing.T) {
	ctx, s, f := scanJobsPostgresFixture(t)
	owner := scanJobsOwner(t, ctx, s, 0, false)
	const callers = 16
	gate := make(chan struct{})
	results := make(chan scanJobData, callers)
	failures := make(chan error, callers)
	var workers sync.WaitGroup
	for i := 0; i < callers; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-gate
			job, err := owner.submit(ctx, "Bearer "+scanJobsRuntimeAdmin, f.LibraryID, true)
			if err != nil {
				failures <- err
				return
			}
			results <- job
		}()
	}
	close(gate)
	done := make(chan struct{})
	go func() { workers.Wait(); close(done) }()
	scanJobsWait(t, done)
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent submission failed: %T", err)
	}
	var first string
	count := 0
	for job := range results {
		if first == "" {
			first = job.ID
		}
		if job.ID != first || job.Status != "queued" || job.Finished != nil || job.Error != nil {
			t.Fatal("concurrent submissions did not share one queued job")
		}
		count++
	}
	var durable int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM scan_jobs`).Scan(&durable); err != nil || durable != 1 || count != callers {
		t.Fatalf("durable concurrent rows=%d callers=%d error=%T", durable, count, err)
	}
}

func TestScanJobsPostgresRestartScopeAndSingleOwner(t *testing.T) {
	ctx, s, f := scanJobsPostgresFixture(t)
	for _, row := range f.Restart.Before {
		scanJobsSeedRow(t, ctx, s, row)
		row.ID += "-local"
		row.LibraryID = f.SecondLibraryID
		scanJobsSeedRow(t, ctx, s, row)
	}
	owner := scanJobsOwner(t, ctx, s, 0, false)
	for _, before := range f.Restart.Before {
		after := scanJobsReadRow(t, ctx, s, before.ID)
		if before.Status == "queued" || before.Status == "running" {
			if after.Status != "interrupted" || after.Error == nil || *after.Error != "서버가 다시 시작됐습니다. 스캔을 다시 실행하세요." ||
				after.FinishedAt == nil || !reflect.DeepEqual(after.Progress, before.Progress) {
				t.Fatal("remote restart recovery differs from Python contract")
			}
		} else if !reflect.DeepEqual(before, after) {
			t.Fatal("restart modified terminal remote job")
		}
		before.ID += "-local"
		before.LibraryID = f.SecondLibraryID
		if !reflect.DeepEqual(before, scanJobsReadRow(t, ctx, s, before.ID)) {
			t.Fatal("Go owner recovered local Python scanner jobs")
		}
	}
	second, err := newScanJobsRuntime(ctx, s, 0, false)
	if second != nil {
		second.close()
		t.Fatal("second scan owner acquired the advisory guard")
	}
	var conflict *coreHTTPError
	if !errors.As(err, &conflict) || conflict.Status != 409 {
		t.Fatalf("second owner conflict type=%T", err)
	}
	owner.close()
	replacement := scanJobsOwner(t, ctx, s, 0, false)
	if replacement.ctx.Err() != nil {
		t.Fatal("closing owner did not release advisory guard")
	}
	// Startup scheduling claims only the remote scope; existing local queued
	// rows must remain untouched even while the Go worker is running.
	replacement.startup = true
	entered := make(chan struct{})
	replacement.execute = func(scanCtx context.Context, library, jobID string, progress func(map[string]any) error) (map[string]any, error) {
		if library != f.LibraryID {
			t.Error("startup worker claimed a local library")
		}
		close(entered)
		<-scanCtx.Done()
		return nil, scanCtx.Err()
	}
	replacement.start()
	scanJobsWait(t, entered)
	replacement.close()
	for _, before := range f.Restart.Before {
		before.ID += "-local"
		before.LibraryID = f.SecondLibraryID
		if !reflect.DeepEqual(before, scanJobsReadRow(t, ctx, s, before.ID)) {
			t.Fatal("startup worker changed local scan state")
		}
	}
}

func TestScanJobsPostgresWorkerContracts(t *testing.T) {
	if os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN") == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	}
	f := loadScanJobsContracts(t)
	for _, c := range f.WorkerCases {
		if c.Final.ID == "" {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			ctx, s, fixture := scanJobsPostgresFixture(t)
			owner := scanJobsOwner(t, ctx, s, 0, false)
			entered := make(chan struct{})
			release := make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(unblock)
			owner.execute = func(scanCtx context.Context, library, jobID string, progress func(map[string]any) error) (map[string]any, error) {
				if err := progress(fixture.Progress); err != nil {
					return nil, err
				}
				close(entered)
				select {
				case <-release:
				case <-scanCtx.Done():
					if c.Name != "stop after progress" {
						return nil, scanCtx.Err()
					}
				}
				if c.Name == "ValueError" || c.Name == "OSError" {
					return nil, &scanFailure{c.Name, "private synthetic connection text must not escape"}
				}
				if c.Name == "missing report status" {
					return map[string]any{"added": 0}, nil
				}
				return c.ScannerReport, nil
			}
			// A canceled submission request must not own the worker context.
			requestCtx, cancelRequest := context.WithCancel(ctx)
			job, err := owner.submit(requestCtx, "Bearer "+scanJobsRuntimeAdmin, fixture.LibraryID, true)
			if err != nil {
				t.Fatal(err)
			}
			cancelRequest()
			owner.start()
			scanJobsWait(t, entered)
			running := scanJobsReadRow(t, ctx, s, job.ID)
			if running.Status != "running" || running.FinishedAt != nil || running.Error != nil || !reflect.DeepEqual(running.Progress, c.Running.Progress) {
				t.Fatal("durable worker progress differs from Python fixture")
			}
			repeated, err := owner.submit(ctx, "", fixture.LibraryID, false)
			if err != nil || repeated.ID != job.ID || repeated.Status != "running" {
				t.Fatal("worker running job dedup differs")
			}
			if strings.HasPrefix(c.Name, "stop ") {
				closed := make(chan struct{})
				go func() { owner.close(); close(closed) }()
				scanJobsWait(t, closed)
			} else {
				unblock()
			}
			final := scanJobsWaitTerminal(t, ctx, s, job.ID)
			if final.Status != c.Final.Status || !reflect.DeepEqual(final.Progress, c.Final.Progress) ||
				!reflect.DeepEqual(final.Error, c.Final.Error) || final.FinishedAt == nil {
				t.Fatalf("worker terminal differs: got=%+v want=%+v", final, c.Final)
			}
			if _, err := time.Parse(time.RFC3339Nano, *final.FinishedAt); err != nil {
				t.Fatal("worker finish timestamp is invalid")
			}
			if !strings.HasPrefix(c.Name, "stop ") {
				owner.close()
			}
		})
	}
}

func TestScanJobsPostgresDueContracts(t *testing.T) {
	ctx, s, f := scanJobsPostgresFixture(t)
	owner := scanJobsOwner(t, ctx, s, 300*time.Second, false)
	for _, c := range f.DueCases {
		t.Run(c.Name, func(t *testing.T) {
			scanJobsSQL(t, ctx, s.pool, `DELETE FROM scan_jobs`)
			scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET last_scan=$2 WHERE id=$1`, f.LibraryID, c.LastScan)
			for _, row := range c.InitialJobs {
				scanJobsSeedRow(t, ctx, s, row)
			}
			owner.interval = time.Duration(c.IntervalSeconds) * time.Second
			owner.started, _ = time.Parse(time.RFC3339Nano, c.StartedAt)
			// A Go time.Time always carries a location. Rejecting timezone-free
			// text occurs at parsing, rather than passing Python's naive datetime.
			stamp, parseErr := time.Parse(time.RFC3339Nano, c.Timestamp)
			if parseErr != nil {
				if c.Name != "naive supplied timestamp" {
					t.Fatal(parseErr)
				}
				t.Log("intentional boundary difference: Go rejects a timezone-free timestamp before enqueueDue")
				return
			}
			if c.Stopping {
				// Exercise canceled-runtime disabled scheduling without releasing
				// the single owner guard used by subsequent fixture cases.
				stoppedCtx, cancel := context.WithCancel(ctx)
				cancel()
				stopped := &scanJobsRuntime{s: s, ctx: stoppedCtx, interval: owner.interval, started: owner.started}
				rows, err := stopped.enqueueDue(ctx, stamp)
				if err != nil || len(rows) != 0 {
					t.Fatal("stopped runtime enqueued a periodic scan")
				}
				return
			}
			rows, err := owner.enqueueDue(ctx, stamp)
			if c.ErrorClass != nil {
				if scanFailureKind(err) != "ValueError" || err == nil {
					t.Fatalf("invalid durable time error type=%T", err)
				}
				// Python raises TypeError for naive durable dates; Go reports a
				// sanitized ValueError from its timezone-aware parser.
				return
			}
			want := len(c.Result)
			if c.Name == "SQL max is lexical across offsets" {
				want = 0 // Intentional fix: compare every attempt chronologically.
			}
			if err != nil || len(rows) != want {
				t.Fatalf("periodic due count=%d want=%d error=%T", len(rows), want, err)
			}
			var count int
			if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM scan_jobs`).Scan(&count); err != nil || count != len(c.InitialJobs)+want {
				t.Fatal("periodic scan persistence changed")
			}
			if want > 0 {
				second, err := owner.enqueueDue(ctx, stamp)
				if err != nil || len(second) != 0 {
					t.Fatal("durable queued job did not suppress repeat scheduling")
				}
			}
		})
	}
}

func TestScanJobsPostgresDoesNotScheduleDisabledSources(t *testing.T) {
	ctx, s, f := scanJobsPostgresFixture(t)
	owner := scanJobsOwner(t, ctx, s, 300*time.Second, false)
	owner.started = time.Now().Add(-10 * time.Minute)

	scanJobsSQL(t, ctx, s.pool, `UPDATE remote_sources SET enabled=false WHERE library_id=$1`, f.LibraryID)
	startup, err := owner.scheduledLibraries(ctx)
	if err != nil || len(startup) != 0 {
		t.Fatalf("disabled source selected at startup: %v, %v", startup, err)
	}
	if jobs, err := owner.enqueueDue(ctx, time.Now()); err != nil || len(jobs) != 0 {
		t.Fatalf("disabled source selected periodically: %v, %v", jobs, err)
	}
	var count int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM scan_jobs`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("disabled source created jobs: %d, %v", count, err)
	}

	scanJobsSQL(t, ctx, s.pool, `UPDATE remote_sources SET enabled=true WHERE library_id=$1`, f.LibraryID)
	startup, err = owner.scheduledLibraries(ctx)
	if err != nil || !reflect.DeepEqual(startup, []string{f.LibraryID}) {
		t.Fatalf("re-enabled source was not selected at startup: %v, %v", startup, err)
	}
	jobs, err := owner.enqueueDue(ctx, time.Now())
	if err != nil || len(jobs) != 1 || jobs[0].Library != f.LibraryID {
		t.Fatalf("re-enabled source was not selected periodically: %v, %v", jobs, err)
	}
}

func TestScanJobsPostgresLibraryLastSuccessfulFullScan(t *testing.T) {
	ctx, s, f := scanJobsPostgresFixture(t)
	s.upstream, s.proxy = nil, nil
	s.lifecycle = &standaloneLifecycle{ctx: ctx}
	const success = "2026-01-02T00:00:00+00:00"
	const lastPartial = "2026-01-03T00:00:00+00:00"
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET last_scan=$2 WHERE id=$1`, f.LibraryID, lastPartial)
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET last_scan=$2 WHERE id=$1`, f.SecondLibraryID, lastPartial)
	scanJobsSQL(t, ctx, s.pool, `
INSERT INTO scan_jobs(id,library_id,status,created_at,finished_at,progress) VALUES
 ('complete',$1,'complete',$3,$3,jsonb_build_object('status','complete','finished_at',$3::varchar)),
 ('earlier',$1,'complete',$3,'2026-01-02T02:00:00+03:00','{"status":"complete","finished_at":"2026-01-02T02:00:00+03:00"}'),
 ('partial',$1,'partial',$4,$4,jsonb_build_object('status','partial','finished_at',$4::varchar)),
 ('failed',$1,'failed',$4,'2026-01-04T00:00:00Z','{}'),
 ('folder',$1,'complete',$4,'2026-01-05T00:00:00Z','{"status":"complete","finished_at":"2026-01-05T00:00:00Z","folder_path":"Synthetic"}'),
 ('recovery',$1,'complete',$4,'2026-01-06T00:00:00Z','{"status":"complete","finished_at":"2026-01-06T00:00:00Z","recovery":"apply"}'),
 ('invalid',$1,'complete',$4,'not-a-time','{"status":"complete","finished_at":"not-a-time"}'),
 ('legacy',$2,'complete',$4,$4,'{}')`, f.LibraryID, f.SecondLibraryID, success, lastPartial)

	read := func(token string) map[string]map[string]any {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/libraries", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var rows []map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil {
			t.Fatalf("GET libraries: %d %s", w.Code, w.Body.String())
		}
		out := make(map[string]map[string]any, len(rows))
		for _, row := range rows {
			out[row["id"].(string)] = row
		}
		return out
	}
	owner := read(scanJobsRuntimeAdmin)
	if len(owner) != 2 || owner[f.LibraryID]["last_successful_scan"] != success || owner[f.LibraryID]["last_scan"] != lastPartial {
		t.Fatalf("owner timestamps: %+v", owner)
	}
	if value, present := owner[f.SecondLibraryID]["last_successful_scan"]; !present || value != nil {
		t.Fatalf("unproven history should remain null: %+v", owner[f.SecondLibraryID])
	}
	reader := read(scanJobsRuntimeReader)
	if row := reader[f.LibraryID]; len(reader) != 1 || row["last_successful_scan"] != success || row["path"] != nil || row["scan_report"] != nil {
		t.Fatalf("scoped library metadata: %+v", reader)
	}
}
