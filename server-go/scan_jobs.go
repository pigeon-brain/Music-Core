package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type scanJobData struct {
	ID          string          `json:"id"`
	Library     string          `json:"library_id"`
	Status      string          `json:"status"`
	Created     string          `json:"created_at"`
	Finished    *string         `json:"finished_at"`
	Progress    json.RawMessage `json:"progress"`
	Error       *string         `json:"error"`
	httpFailure *coreHTTPError
}

const scanJobColumns = `id,library_id,status,created_at,finished_at,progress,error`
const scanHTTPFailureKey = "__musiccore_go_http_failure"

func scanJobRow(row pgx.Row) (scanJobData, error) {
	var job scanJobData
	err := row.Scan(&job.ID, &job.Library, &job.Status, &job.Created, &job.Finished, &job.Progress, &job.Error)
	// Keep HTTP failure details durable for synchronous waiters without changing
	// the public async-job progress/error contract. Older jobs have no envelope.
	var progress map[string]json.RawMessage
	if err == nil && json.Unmarshal(job.Progress, &progress) == nil {
		if raw, exists := progress[scanHTTPFailureKey]; exists {
			var failure coreHTTPError
			if json.Unmarshal(raw, &failure) == nil && failure.Status >= 400 && failure.Status <= 599 {
				job.httpFailure = &failure
			}
			delete(progress, scanHTTPFailureKey)
			job.Progress, err = json.Marshal(progress)
		}
	}
	return job, err
}

// Only explicitly public HTTP contracts may be persisted. Generic errors can
// contain connection strings, passwords and local paths and must never enter it.
func scanPublicHTTPFailure(err error) *coreHTTPError {
	var contract *coreHTTPError
	var media *mediaFailure
	if errors.As(err, &contract) && contract.Status >= 400 && contract.Status <= 599 {
		return contract
	}
	if errors.As(err, &media) && media.status >= 400 && media.status <= 599 {
		return &coreHTTPError{media.status, media.message}
	}
	return nil
}

type scanFailure struct{ kind, message string }

func (e *scanFailure) Error() string      { return e.message }
func scanValueError(message string) error { return &scanFailure{"ValueError", message} }

func scanFailureKind(err error) string {
	var value *scanFailure
	if errors.As(err, &value) {
		return value.kind
	}
	var contract *coreHTTPError
	var media *mediaFailure
	if errors.As(err, &contract) || errors.As(err, &media) {
		return "HTTPException"
	}
	return "RuntimeError" // Never serialize connection/error text or paths.
}

// A durable SQL queue replaces the Python process's unbounded pending queue.
// Its single owner connection is separate from request/scan pool connections.
type scanJobsRuntime struct {
	s             *server
	ctx           context.Context
	cancel        context.CancelFunc
	wake          chan struct{}
	wg            sync.WaitGroup
	guard         *pgx.Conn
	guardMu       sync.Mutex
	interval      time.Duration
	startup       bool
	started       time.Time
	mu            sync.Mutex
	scheduleError *string
	execute       func(context.Context, string, string, func(map[string]any) error) (map[string]any, error)
}

func newScanJobsRuntime(parent context.Context, s *server, interval time.Duration, startup bool) (*scanJobsRuntime, error) {
	if interval != 0 && (interval < 300*time.Second || interval > 604800*time.Second || interval%time.Second != 0) {
		return nil, scanValueError("스캔 간격이 올바르지 않습니다.")
	}
	ctx, cancel := context.WithCancel(parent)
	r := &scanJobsRuntime{s: s, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), interval: interval, startup: startup, started: time.Now().UTC(), execute: s.scanLibrary}
	connectCtx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	guard, err := pgx.ConnectConfig(connectCtx, s.pool.Config().ConnConfig.Copy())
	if err != nil {
		cancel()
		return nil, err
	}
	r.guard = guard
	var held bool
	err = guard.QueryRow(connectCtx, `SELECT pg_try_advisory_lock(714260101)`).Scan(&held)
	if err != nil || !held {
		guard.Close(context.Background())
		cancel()
		if err == nil {
			err = &coreHTTPError{409, "다른 Go 스캔 작업자가 실행 중입니다."}
		}
		return nil, err
	}
	// Local scope is claimed only with the verified Linux metadata owner.
	_, err = s.pool.Exec(connectCtx, `UPDATE scan_jobs j SET status='interrupted',finished_at=$1,error='서버가 다시 시작됐습니다. 스캔을 다시 실행하세요.' WHERE j.status IN ('queued','running') AND (EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=j.library_id AND s.kind='navidrome') OR ($2::boolean AND NOT EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=j.library_id)))`, playbackStamp(time.Now()), s.localScanEnabled())
	if err != nil {
		guard.Close(context.Background())
		cancel()
		return nil, err
	}
	return r, nil
}

func (r *scanJobsRuntime) start() {
	r.wg.Add(2)
	go func() { defer r.wg.Done(); r.work() }()
	go func() { defer r.wg.Done(); r.schedule() }()
	if r.startup {
		ids, err := r.remoteLibraries(r.ctx)
		if err == nil {
			for _, id := range ids {
				if _, err = r.submit(r.ctx, "", id, false); err != nil {
					break
				}
			}
		}
		if err != nil {
			r.setScheduleError(err)
		}
	}
	r.notify()
}

func (r *scanJobsRuntime) notify() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}
func (r *scanJobsRuntime) close() {
	if r == nil {
		return
	}
	r.cancel()
	r.wg.Wait()
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	r.guardMu.Lock()
	defer r.guardMu.Unlock()
	_ = r.guard.Close(ctx)
}

func (r *scanJobsRuntime) submit(parent context.Context, auth, library string, admin bool) (scanJobData, error) {
	ctx, stop := context.WithTimeout(parent, 10*time.Second)
	defer stop()
	if r.ctx.Err() != nil {
		return scanJobData{}, r.ctx.Err()
	}
	tx, err := r.s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return scanJobData{}, err
	}
	defer tx.Rollback(ctx)
	if admin {
		if _, err = r.s.authenticateAdmin(ctx, tx, auth); err != nil {
			return scanJobData{}, err
		}
	}
	var id string
	err = tx.QueryRow(ctx, `SELECT id FROM libraries WHERE id=$1 FOR UPDATE`, library).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return scanJobData{}, &coreHTTPError{404, "라이브러리를 찾을 수 없습니다."}
	}
	if err != nil {
		return scanJobData{}, err
	}
	var supported bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM remote_sources WHERE library_id=$1 AND kind='navidrome') OR ($2::boolean AND NOT EXISTS(SELECT 1 FROM remote_sources WHERE library_id=$1))`, library, r.s.localScanEnabled()).Scan(&supported); err != nil {
		return scanJobData{}, err
	}
	if !supported {
		return scanJobData{}, errMediaLegacy
	}
	current, err := scanJobRow(tx.QueryRow(ctx, `SELECT `+scanJobColumns+` FROM scan_jobs WHERE library_id=$1 AND status IN ('queued','running') ORDER BY created_at,id LIMIT 1`, library))
	if err == nil {
		return current, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return scanJobData{}, err
	}
	job, err := insertQueuedScanJob(ctx, tx, library)
	if err != nil {
		return scanJobData{}, err
	}
	if r.ctx.Err() != nil {
		return scanJobData{}, r.ctx.Err()
	}
	if err = tx.Commit(ctx); err != nil {
		return scanJobData{}, err
	}
	r.notify()
	return job, nil
}

// Source registration uses the same durable job shape inside its own commit.
func insertQueuedScanJob(ctx context.Context, tx pgx.Tx, library string) (scanJobData, error) {
	jobID, err := documentID()
	if err != nil {
		return scanJobData{}, err
	}
	return scanJobRow(tx.QueryRow(ctx, `INSERT INTO scan_jobs(id,library_id,status,created_at,progress) VALUES($1,$2,'queued',$3,'{}') RETURNING `+scanJobColumns, jobID, library, playbackStamp(time.Now())))
}

func (r *scanJobsRuntime) claim() (scanJobData, error) {
	ctx, stop := context.WithTimeout(r.ctx, 10*time.Second)
	defer stop()
	return scanJobRow(r.s.pool.QueryRow(ctx, `UPDATE scan_jobs SET status='running' WHERE id=(SELECT j.id FROM scan_jobs j WHERE j.status='queued' AND (EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=j.library_id AND s.kind='navidrome') OR ($1::boolean AND NOT EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=j.library_id))) ORDER BY j.created_at,j.id LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING `+scanJobColumns, r.s.localScanEnabled()))
}

func (r *scanJobsRuntime) progress(ctx context.Context, id string, value map[string]any) error {
	if r.ctx.Err() != nil {
		return r.ctx.Err()
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	writeCtx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	changed, err := r.s.pool.Exec(writeCtx, `UPDATE scan_jobs SET progress=$2 WHERE id=$1 AND status='running'`, id, raw)
	if err == nil && changed.RowsAffected() != 1 {
		err = scanValueError("스캔 작업 소유권이 변경됐습니다.")
	}
	return err
}

func (r *scanJobsRuntime) finish(job scanJobData, report map[string]any, scanErr error) {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	status := "failed"
	var message *string
	raw := job.Progress
	if scanErr == nil {
		if _, exists := report["status"]; !exists {
			scanErr = &scanFailure{"KeyError", "스캔 결과 상태가 없습니다."}
		}
	}
	if scanErr == nil {
		status, _ = report["status"].(string)
		if status == "unavailable" {
			status = "failed"
		}
		if encoded, err := json.Marshal(report); err == nil {
			raw = encoded
		}
	} else {
		value := "스캔 실패 (" + scanFailureKind(scanErr) + ")"
		if r.ctx.Err() != nil {
			status = "interrupted"
			value = "서버 종료로 스캔을 중단했습니다. 다시 실행하세요."
		}
		message = &value
		// Preserve durable progress rather than replacing it with the claim snapshot.
		_ = r.s.pool.QueryRow(ctx, `SELECT progress FROM scan_jobs WHERE id=$1`, job.ID).Scan(&raw)
		if status != "interrupted" {
			if failure := scanPublicHTTPFailure(scanErr); failure != nil {
				var progress map[string]json.RawMessage
				if json.Unmarshal(raw, &progress) == nil && progress != nil {
					progress[scanHTTPFailureKey], _ = json.Marshal(failure)
					if encoded, err := json.Marshal(progress); err == nil {
						raw = encoded
					}
				}
			}
		}
	}
	_, err := r.s.pool.Exec(ctx, `UPDATE scan_jobs SET status=$2,finished_at=$3,progress=$4,error=$5 WHERE id=$1 AND status='running'`, job.ID, status, playbackStamp(time.Now()), raw, message)
	if err != nil {
		r.setScheduleError(err)
	}
}

func (r *scanJobsRuntime) work() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if r.ctx.Err() != nil {
			return
		}
		job, err := r.claim()
		if err == nil {
			// Remote reads impose their own 600-second timeout. A local walk may
			// legitimately take longer; shutdown and durable job fences cancel it.
			ctx, stop := context.WithCancel(r.ctx)
			report, scanErr := r.execute(ctx, job.Library, job.ID, func(value map[string]any) error { return r.progress(ctx, job.ID, value) })
			stop()
			r.finish(job, report, scanErr)
			if scanErr == nil && r.s.warmer != nil && (report["status"] == "complete" || report["status"] == "partial") && (tracksTruth(report["added"]) || tracksTruth(report["updated"]) || tracksTruth(report["moved"])) {
				r.s.warmer.submit(job.Library)
			}
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) && r.ctx.Err() == nil {
			r.setScheduleError(err)
		}
		select {
		case <-r.ctx.Done():
			return
		case <-r.wake:
		case <-ticker.C:
		}
	}
}

func (r *scanJobsRuntime) setScheduleError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.scheduleError = nil
	} else {
		message := "정기 스캔 예약 실패 (" + scanFailureKind(err) + ")"
		r.scheduleError = &message
	}
}

func (r *scanJobsRuntime) remoteLibraries(ctx context.Context) ([]string, error) {
	rows, err := r.s.pool.Query(ctx, `SELECT l.id FROM libraries l WHERE EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=l.id AND s.kind='navidrome') OR ($1::boolean AND NOT EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=l.id)) ORDER BY l.id`, r.s.localScanEnabled())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *scanJobsRuntime) enqueueDue(parent context.Context, timestamp time.Time) ([]scanJobData, error) {
	result := []scanJobData{}
	if r.interval == 0 || r.ctx.Err() != nil {
		return result, nil
	}
	ctx, stop := context.WithTimeout(parent, 10*time.Second)
	defer stop()
	// Compare instants, not lexical timestamps with different UTC offsets.
	rows, err := r.s.pool.Query(ctx, `SELECT l.id,l.last_scan,(SELECT coalesce(j.finished_at,j.created_at) FROM scan_jobs j WHERE j.library_id=l.id ORDER BY coalesce(j.finished_at,j.created_at)::timestamptz DESC LIMIT 1) FROM libraries l WHERE (EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=l.id AND s.kind='navidrome') OR ($1::boolean AND NOT EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=l.id))) AND NOT EXISTS(SELECT 1 FROM scan_jobs j WHERE j.library_id=l.id AND j.status IN('queued','running')) ORDER BY l.id`, r.s.localScanEnabled())
	if err != nil {
		return nil, scanScheduleError(err)
	}
	defer rows.Close()
	due := []string{}
	for rows.Next() {
		var id string
		var last, attempt *string
		if err = rows.Scan(&id, &last, &attempt); err != nil {
			return nil, err
		}
		previous := r.started
		found := false
		for _, value := range []*string{last, attempt} {
			if value == nil || *value == "" {
				continue
			}
			date, err := time.Parse(time.RFC3339Nano, *value)
			if err != nil {
				return nil, scanValueError("스캔 시각을 읽을 수 없습니다.")
			}
			if !found || date.After(previous) {
				previous = date
			}
			found = true
		}
		if timestamp.Sub(previous) >= r.interval {
			due = append(due, id)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, scanScheduleError(err)
	}
	rows.Close()
	for _, id := range due {
		if r.ctx.Err() != nil {
			break
		}
		job, err := r.submit(parent, "", id, false)
		if err != nil {
			return nil, err
		}
		result = append(result, job)
	}
	return result, nil
}

func scanScheduleError(err error) error {
	var sql *pgconn.PgError
	if errors.As(err, &sql) && (sql.Code == "22007" || sql.Code == "22008") {
		return scanValueError("스캔 시각을 읽을 수 없습니다.")
	}
	return err
}

func (r *scanJobsRuntime) schedule() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case stamp := <-ticker.C:
			r.guardMu.Lock()
			ctx, stop := context.WithTimeout(r.ctx, 5*time.Second)
			err := r.guard.Ping(ctx)
			stop()
			r.guardMu.Unlock()
			if err != nil {
				r.setScheduleError(err)
				r.cancel()
				return
			}
			if r.interval != 0 {
				_, err = r.enqueueDue(r.ctx, stamp)
				r.setScheduleError(err)
			}
		}
	}
}

func (s *server) readScanJobs(ctx context.Context, auth, id string) (any, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = s.authenticateAdmin(ctx, tx, auth); err != nil {
		return nil, err
	}
	if id != "" {
		job, err := scanJobRow(tx.QueryRow(ctx, `SELECT `+scanJobColumns+` FROM scan_jobs WHERE id=$1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			err = &coreHTTPError{404, "스캔 작업을 찾을 수 없습니다."}
		}
		if err != nil {
			return nil, err
		}
		return job, tx.Commit(ctx)
	}
	rows, err := tx.Query(ctx, `SELECT `+scanJobColumns+` FROM scan_jobs ORDER BY created_at DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []scanJobData{}
	for rows.Next() {
		job, err := scanJobRow(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return jobs, tx.Commit(ctx)
}

func (s *server) serveScanJobs(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) == 4 && parts[0] == "api" && parts[1] == "libraries" && parts[2] != "" && parts[3] == "scan" && s.scans != nil && s.upstream == nil {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			detail(w, 405, "Method Not Allowed")
			return true
		}
		value, err := s.synchronousScan(r.Context(), r.Header.Get("Authorization"), parts[2])
		if err != nil {
			writeCoreFailure(w, r, err, "스캔을 처리하지 못했습니다.")
		} else {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			writePlaybackJSONStatus(w, r, http.StatusOK, value)
		}
		return true
	}
	id := ""
	var value any
	var err error
	ctx, stop := context.WithTimeout(r.Context(), 15*time.Second)
	defer stop()
	if r.Method == "GET" && len(parts) >= 2 && len(parts) <= 3 && parts[0] == "api" && parts[1] == "scans" {
		if len(parts) == 3 {
			if parts[2] == "" {
				return false
			}
			id = parts[2]
		}
		value, err = s.readScanJobs(ctx, r.Header.Get("Authorization"), id)
	} else if r.Method == "POST" && len(parts) == 4 && parts[0] == "api" && parts[1] == "libraries" && parts[2] != "" && parts[3] == "scans" && s.scans != nil {
		value, err = s.scans.submit(ctx, r.Header.Get("Authorization"), parts[2], true)
		if errors.Is(err, errMediaLegacy) {
			return false
		}
	} else {
		return false
	}
	if err != nil {
		writeCoreFailure(w, r, err, "스캔 작업을 처리하지 못했습니다.")
	} else {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		status := http.StatusOK
		if r.Method == "POST" {
			status = http.StatusAccepted
		}
		writePlaybackJSONStatus(w, r, status, value)
	}
	return true
}

// Old clients await the report rather than a 202 job envelope. They join the
// same durable owner used by /scans. No DB lease is held while awaiting work;
// every observation rechecks current admin access. A disconnected waiter leaves
// the durable job running, as submission never transfers ownership to HTTP.
func (s *server) synchronousScan(ctx context.Context, auth, library string) (json.RawMessage, error) {
	job, err := s.scans.submit(ctx, auth, library, true)
	if errors.Is(err, errMediaLegacy) {
		err = &coreHTTPError{501, "이 라이브러리의 스캔은 아직 Go에서 지원하지 않습니다."}
	}
	if err != nil {
		return nil, err
	}
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		readCtx, stop := context.WithTimeout(ctx, 10*time.Second)
		value, err := s.readScanJobs(readCtx, auth, job.ID)
		stop()
		if err != nil {
			return nil, err
		}
		current := value.(scanJobData)
		if current.Status != "queued" && current.Status != "running" {
			if current.Error != nil {
				status := http.StatusInternalServerError
				if current.Status == "interrupted" {
					status = http.StatusServiceUnavailable
				} else if current.Status == "failed" && *current.Error == "스캔 실패 (HTTPException)" && current.httpFailure != nil {
					return nil, current.httpFailure
				} else if *current.Error == "스캔 실패 (ValueError)" {
					status = http.StatusBadRequest
				}
				return nil, &coreHTTPError{status, *current.Error}
			}
			return current.Progress, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.scans.ctx.Done():
			return nil, &coreHTTPError{503, "스캔 작업자가 중단됐습니다. 다시 실행하세요."}
		case <-tick.C:
		}
	}
}
