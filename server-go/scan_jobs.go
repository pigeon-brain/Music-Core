package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type scanJobData struct {
	ID          string             `json:"id"`
	Library     string             `json:"library_id"`
	Status      string             `json:"status"`
	Created     string             `json:"created_at"`
	Finished    *string            `json:"finished_at"`
	Progress    json.RawMessage    `json:"progress"`
	Error       *string            `json:"error"`
	Failure     *scanJobFailure    `json:"failure,omitempty"`
	Operation   *scanOperationView `json:"operation,omitempty"`
	Retry       *scanRetryState    `json:"retry,omitempty"`
	RetryOf     *string            `json:"retry_of,omitempty"`
	RetryJobID  *string            `json:"retry_job_id,omitempty"`
	request     *scanJobRequest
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
		var changed bool
		if raw, exists := progress[scanJobFailureKey]; exists {
			var failure scanJobFailure
			if json.Unmarshal(raw, &failure) == nil && failure.valid() {
				job.Failure = &failure
			}
			delete(progress, scanJobFailureKey)
			changed = true
		}
		if raw, exists := progress[scanHTTPFailureKey]; exists {
			var failure coreHTTPError
			if json.Unmarshal(raw, &failure) == nil && failure.Status >= 400 && failure.Status <= 599 {
				job.httpFailure = &failure
				operation := job.operation()
				if operation.Recovery != "" || operation.FolderPath != "" {
					progress["message"], _ = json.Marshal(failure.Message)
				}
			}
			delete(progress, scanHTTPFailureKey)
			changed = true
		}
		if changed {
			job.Progress, err = json.Marshal(progress)
		}
	}
	// Older interrupted rows also have a definitive classification.
	if err == nil && job.Failure == nil && job.Status == "interrupted" {
		job.Failure = &scanJobFailure{Code: scanInterrupted}
	}
	return job, err
}

type scanOperation struct {
	Recovery       string `json:"recovery,omitempty"`
	VerificationID string `json:"verification_id,omitempty"`
	VerifyContents bool   `json:"verify_contents,omitempty"`
	FolderPath     string `json:"folder_path,omitempty"`
}

func (job scanJobData) operation() scanOperation {
	if job.request != nil {
		return job.request.Operation
	}
	var operation scanOperation
	_ = json.Unmarshal(job.Progress, &operation)
	return operation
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
		_, err := r.enqueueAutomatic(r.ctx, r.started, scanStartup)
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
	return r.submitOperation(parent, auth, library, admin, scanOperation{})
}

func (r *scanJobsRuntime) submitOperation(parent context.Context, auth, library string, admin bool, operation scanOperation) (scanJobData, error) {
	return r.submitScan(parent, auth, library, admin, operation, scanManual, time.Time{})
}

func (r *scanJobsRuntime) submitScan(parent context.Context, auth, library string, admin bool, operation scanOperation, initiator string, stamp time.Time) (scanJobData, error) {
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
	if initiator != scanManual {
		state, err := r.autoScanState(ctx, tx, library, stamp, initiator)
		if err != nil {
			return scanJobData{}, err
		}
		if state.Status != "ready" {
			return scanJobData{}, errAutoScanSkipped
		}
	}
	var local, navidrome bool
	if err = tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM remote_sources WHERE library_id=$1),
 EXISTS(SELECT 1 FROM remote_sources WHERE library_id=$1 AND kind='navidrome')`, library).Scan(&local, &navidrome); err != nil {
		return scanJobData{}, err
	}
	local = local && r.s.localScanEnabled()
	if (operation.VerifyContents || operation.FolderPath != "") && !local {
		return scanJobData{}, &coreHTTPError{409, "이 스캔 작업은 로컬 음악 폴더에서만 사용할 수 있습니다."}
	}
	if !local && !navidrome {
		return scanJobData{}, errMediaLegacy
	}
	if operation.Recovery != "" {
		current, err := scanLocalReadLibrary(ctx, tx, library, false)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && current.Status != "unavailable" {
			return scanJobData{}, rootRecoveryConflict()
		}
		if err != nil {
			return scanJobData{}, err
		}
	}
	current, err := scanJobRow(tx.QueryRow(ctx, `SELECT `+scanJobColumns+` FROM scan_jobs WHERE library_id=$1 AND status IN ('queued','running') ORDER BY created_at,id LIMIT 1`, library))
	if err == nil {
		if err = current.loadRequest(ctx, tx); err != nil {
			return scanJobData{}, err
		}
		if current.RetryOf == nil {
			current.Operation = nil // Preserve the ordinary submission envelope.
		}
		if current.request != nil && current.request.unsupported || current.operation() != operation {
			return scanJobData{}, &coreHTTPError{409, "이 라이브러리에서 다른 스캔 또는 복구 작업이 진행 중입니다."}
		}
		return current, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return scanJobData{}, err
	}
	scope, err := readScanSourceScope(ctx, tx, library)
	if err != nil {
		return scanJobData{}, err
	}
	job, err := insertQueuedScanRequest(ctx, tx, library, operation, scope.fingerprint, nil, initiator)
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
	scope, err := readScanSourceScope(ctx, tx, library)
	if err != nil {
		return scanJobData{}, err
	}
	return insertQueuedScanRequest(ctx, tx, library, scanOperation{}, scope.fingerprint, nil, scanManual)
}

func insertQueuedScanRequest(ctx context.Context, tx pgx.Tx, library string, operation scanOperation, fingerprint string, retryOf *string, initiator string) (scanJobData, error) {
	jobID, err := documentID()
	if err != nil {
		return scanJobData{}, err
	}
	progress, err := json.Marshal(operation)
	if err != nil {
		return scanJobData{}, err
	}
	job, err := scanJobRow(tx.QueryRow(ctx, `INSERT INTO scan_jobs(id,library_id,status,created_at,progress) VALUES($1,$2,'queued',$3,$4) RETURNING `+scanJobColumns, jobID, library, playbackStamp(time.Now()), progress))
	if err != nil {
		return scanJobData{}, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO scan_job_requests(job_id,operation,source_fingerprint,retry_of,initiator) VALUES($1,$2,$3,$4,$5)`, jobID, progress, fingerprint, retryOf, initiator); err != nil {
		return scanJobData{}, err
	}
	job.request = &scanJobRequest{Operation: operation, Fingerprint: fingerprint}
	job.RetryOf = retryOf
	if retryOf != nil {
		view := operation.view()
		job.Operation = &view
	}
	return job, nil
}

func (r *scanJobsRuntime) claim() (scanJobData, error) {
	ctx, stop := context.WithTimeout(r.ctx, 10*time.Second)
	defer stop()
	tx, err := r.s.pool.Begin(ctx)
	if err != nil {
		return scanJobData{}, err
	}
	defer tx.Rollback(ctx)
	blockedRoots, rootCapacity := r.s.scanRootOpens.availability()
	job, err := scanJobRow(tx.QueryRow(ctx, `
UPDATE scan_jobs SET status='running' WHERE id=(
 SELECT j.id FROM scan_jobs j JOIN libraries l ON l.id=j.library_id
 WHERE j.status='queued' AND (
  EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=j.library_id AND s.kind='navidrome')
  OR (($2::boolean AND EXISTS(SELECT 1 FROM scan_job_requests r WHERE r.job_id=j.id AND r.retry_of IS NOT NULL))
      OR ($1::boolean AND NOT EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=j.library_id)))
     AND (EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=j.library_id)
          OR ($3::boolean AND NOT (l.root=ANY($4::text[]))))
 )
 ORDER BY j.created_at,j.id LIMIT 1 FOR UPDATE OF j SKIP LOCKED
) RETURNING `+scanJobColumns, r.s.localScanEnabled(), r.s.upstream == nil, rootCapacity, blockedRoots))
	if err != nil {
		return scanJobData{}, err
	}
	if err = job.loadRequest(ctx, tx); err != nil {
		return scanJobData{}, err
	}
	return job, tx.Commit(ctx)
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
	var failure scanFailureCode
	var httpFailure *coreHTTPError
	if scanErr == nil {
		status, _ = report["status"].(string)
		if status == "unavailable" {
			status = "failed"
			failure = scanStorageUnavailable
		}
		if encoded, err := json.Marshal(report); err == nil {
			raw = encoded
		}
	} else {
		value := "스캔 실패 (" + scanFailureKind(scanErr) + ")"
		failure = scanFailureCodeOf(scanErr)
		if r.ctx.Err() != nil || failure == scanInterrupted {
			status = "interrupted"
			failure = scanInterrupted
			value = "서버 종료로 스캔을 중단했습니다. 다시 실행하세요."
		} else {
			httpFailure = scanPublicHTTPFailure(scanErr)
		}
		message = &value
		// Preserve durable progress rather than replacing it with the claim snapshot.
		_ = r.s.pool.QueryRow(ctx, `SELECT progress FROM scan_jobs WHERE id=$1`, job.ID).Scan(&raw)
	}
	if failure != "" {
		encoded, err := scanTerminalProgress(raw, failure, httpFailure)
		if err != nil {
			r.setScheduleError(err)
			return
		}
		raw = encoded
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
			progress := func(value map[string]any) error { return r.progress(ctx, job.ID, value) }
			var report map[string]any
			var scanErr error
			operation := job.operation()
			if job.RetryOf != nil {
				scanErr = fenceScanRetry(ctx, r.s.pool, job.ID, job.Library)
			}
			switch {
			case scanErr != nil:
				// Reject a queued retry whose original source changed.
			case job.request != nil && job.request.unsupported:
				scanErr = scanCategorize(scanInvalidFormat, scanValueError("저장된 스캔 범위를 읽을 수 없습니다."))
			case operation.Recovery != "":
				report, scanErr = r.s.runRootRecovery(ctx, job, progress)
			case operation.VerifyContents || operation.FolderPath != "":
				report, scanErr = r.s.scanLocalLibrary(ctx, job.Library, job.ID, operation, progress)
			default:
				report, scanErr = r.execute(ctx, job.Library, job.ID, progress)
			}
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

func (r *scanJobsRuntime) scheduledLibraries(ctx context.Context) ([]string, error) {
	rows, err := r.s.pool.Query(ctx, `SELECT l.id FROM libraries l
 WHERE EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=l.id AND s.kind='navidrome' AND s.enabled)
 OR ($1::boolean AND NOT EXISTS(SELECT 1 FROM remote_sources s WHERE s.library_id=l.id))
 ORDER BY l.id`, r.s.localScanEnabled())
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
	if r.interval == 0 {
		return []scanJobData{}, nil
	}
	return r.enqueueAutomatic(parent, timestamp, scanScheduled)
}

func (r *scanJobsRuntime) enqueueAutomatic(parent context.Context, timestamp time.Time, initiator string) ([]scanJobData, error) {
	result := []scanJobData{}
	if r.ctx.Err() != nil {
		return result, nil
	}
	ctx, stop := context.WithTimeout(parent, 10*time.Second)
	defer stop()
	ids, err := r.scheduledLibraries(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if r.ctx.Err() != nil {
			break
		}
		job, err := r.submitScan(parent, "", id, false, scanOperation{}, initiator, timestamp)
		if errors.Is(err, errAutoScanSkipped) {
			continue
		}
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
		if err = s.decorateScanJob(ctx, tx, &job); err != nil {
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
	for i := range jobs {
		if err = s.decorateScanJob(ctx, tx, &jobs[i]); err != nil {
			return nil, err
		}
	}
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
	} else if r.Method == "POST" && len(parts) == 4 && parts[0] == "api" && parts[1] == "scans" && parts[2] != "" && parts[3] == "retry" && s.scans != nil {
		raw, readErr := io.ReadAll(io.LimitReader(r.Body, (16<<10)+1))
		var input map[string]json.RawMessage
		if readErr != nil || len(raw) > 16<<10 || len(bytes.TrimSpace(raw)) > 0 && (json.Unmarshal(raw, &input) != nil || input == nil || len(input) != 0) {
			detail(w, 422, "재시도에는 새 스캔 범위를 지정할 수 없습니다.")
			return true
		}
		value, err = s.scans.retry(ctx, r.Header.Get("Authorization"), parts[2])
		if errors.Is(err, errMediaLegacy) {
			r.Body = io.NopCloser(bytes.NewReader(raw))
			return false
		}
	} else if r.Method == "POST" && len(parts) == 4 && parts[0] == "api" && parts[1] == "libraries" && parts[2] != "" &&
		(parts[3] == "scans" || parts[3] == "verify-scan" || parts[3] == "folder-scan") && s.scans != nil {
		operation := scanOperation{VerifyContents: parts[3] == "verify-scan"}
		if parts[3] == "folder-scan" {
			raw, ok := readCoreJSONBodyLimit(r, 16<<10)
			var input map[string]any
			if !ok || tracksDecode(raw, &input) != nil || len(input) != 1 {
				detail(w, 422, "스캔할 폴더 경로를 확인해 주세요.")
				return true
			}
			folder, ok := input["path"].(string)
			if !ok || folder == "" || utf8.RuneCountInString(folder) > 2000 || relativeFolder(folder) != nil {
				detail(w, 422, "스캔할 폴더의 상대 경로를 확인해 주세요.")
				return true
			}
			operation.FolderPath = folder
		}
		value, err = s.scans.submitOperation(ctx, r.Header.Get("Authorization"), parts[2], true, operation)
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
