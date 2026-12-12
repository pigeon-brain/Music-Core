package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type scanRequestQuery interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

type scanRetryState struct {
	Eligible bool   `json:"eligible"`
	Reason   string `json:"reason,omitempty"`
	upstream bool
}

type scanOperationView struct {
	Kind       string `json:"kind"`
	FolderPath string `json:"folder_path,omitempty"`
}

type scanJobRequest struct {
	Operation   scanOperation
	Fingerprint string
	unsupported bool
}

type scanSourceScope struct {
	fingerprint string
	kind        string
	remote      bool
	status      string
	enabled     bool
}

func scanScopeFingerprint(fields ...string) string {
	hash := sha256.New()
	for _, field := range fields {
		hash.Write([]byte(field))
		hash.Write([]byte{0})
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func readScanSourceScope(ctx context.Context, db scanRequestQuery, library string) (scanSourceScope, error) {
	var scope scanSourceScope
	var root, identity, generation string
	err := db.QueryRow(ctx, `SELECT l.root,l.root_identity,l.status,COALESCE(s.kind,''),
		COALESCE(s.generation::text,''),COALESCE(s.enabled,true),s.library_id IS NOT NULL
		FROM libraries l LEFT JOIN remote_sources s ON s.library_id=l.id WHERE l.id=$1`, library).
		Scan(&root, &identity, &scope.status, &scope.kind, &generation, &scope.enabled, &scope.remote)
	enabled := "false"
	if scope.enabled {
		enabled = "true"
	}
	scope.fingerprint = scanScopeFingerprint("v1", library, root, identity, scope.kind, generation, enabled)
	return scope, err
}

func (operation scanOperation) view() scanOperationView {
	switch {
	case operation == (scanOperation{}):
		return scanOperationView{Kind: "full"}
	case operation == (scanOperation{VerifyContents: true}):
		return scanOperationView{Kind: "verify_contents"}
	case operation.FolderPath != "" && operation == (scanOperation{FolderPath: operation.FolderPath}) && utf8.RuneCountInString(operation.FolderPath) <= 2000 && relativeFolder(operation.FolderPath) == nil:
		return scanOperationView{Kind: "folder", FolderPath: operation.FolderPath}
	case operation == (scanOperation{Recovery: "verify"}):
		return scanOperationView{Kind: "root_verify"}
	case operation.Recovery == "apply":
		return scanOperationView{Kind: "root_apply"}
	default:
		return scanOperationView{Kind: "unsupported"}
	}
}

func (job *scanJobData) loadRequest(ctx context.Context, db scanRequestQuery) error {
	var raw json.RawMessage
	var request scanJobRequest
	err := db.QueryRow(ctx, `SELECT p.operation,p.source_fingerprint,p.retry_of,
		(SELECT c.job_id FROM scan_job_requests c WHERE c.retry_of=p.job_id)
		FROM scan_job_requests p WHERE p.job_id=$1`, job.ID).
		Scan(&raw, &request.Fingerprint, &job.RetryOf, &job.RetryJobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var operation *scanOperation
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	valid := decoder.Decode(&operation) == nil && operation != nil
	if valid {
		request.Operation = *operation
	}
	view := request.Operation.view()
	request.unsupported = !valid || view.Kind == "unsupported"
	job.request = &request
	if !request.unsupported {
		job.Operation = &view
	}
	return nil
}

func (s *server) retryState(ctx context.Context, db scanRequestQuery, job scanJobData) (*scanRetryState, error) {
	if job.Status != "failed" && job.Status != "interrupted" {
		return nil, nil
	}
	if job.RetryJobID != nil {
		return &scanRetryState{Reason: "already_retried"}, nil
	}
	if job.request == nil {
		return &scanRetryState{Reason: "legacy_scope_unknown"}, nil
	}
	kind := job.request.Operation.view().Kind
	if kind == "root_apply" {
		return &scanRetryState{Reason: "root_verification_required"}, nil
	}
	scope, err := readScanSourceScope(ctx, db, job.Library)
	if err != nil {
		return nil, err
	}
	if scope.fingerprint != job.request.Fingerprint {
		return &scanRetryState{Reason: "source_changed"}, nil
	}
	local := !scope.remote && s.localScanEnabled()
	upstream := !scope.remote && !local && kind == "full" && s.upstream != nil
	if job.request.unsupported || !local && !upstream && !(kind == "full" && scope.kind == "navidrome" && scope.enabled) {
		return &scanRetryState{Reason: "operation_unsupported"}, nil
	}
	if kind == "root_verify" && scope.status != "unavailable" {
		return &scanRetryState{Reason: "root_verification_required"}, nil
	}
	return &scanRetryState{Eligible: true, upstream: upstream}, nil
}

func (r *scanJobsRuntime) retry(ctx context.Context, auth, id string) (scanJobData, error) {
	if r.ctx.Err() != nil {
		return scanJobData{}, r.ctx.Err()
	}
	tx, err := r.s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return scanJobData{}, err
	}
	defer tx.Rollback(ctx)
	actor, err := r.s.authenticateAdmin(ctx, tx, auth)
	if err != nil {
		return scanJobData{}, err
	}
	job, err := scanJobRow(tx.QueryRow(ctx, `SELECT `+scanJobColumns+` FROM scan_jobs WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !slices.Contains(actor.Libraries, job.Library) {
		return scanJobData{}, &coreHTTPError{404, "스캔 작업을 찾을 수 없습니다."}
	}
	if err != nil {
		return scanJobData{}, err
	}
	var library string
	if err = tx.QueryRow(ctx, `SELECT id FROM libraries WHERE id=$1 FOR UPDATE`, job.Library).Scan(&library); err != nil {
		return scanJobData{}, err
	}
	if err = job.loadRequest(ctx, tx); err != nil {
		return scanJobData{}, err
	}
	if job.RetryJobID != nil {
		child, err := scanJobRow(tx.QueryRow(ctx, `SELECT `+scanJobColumns+` FROM scan_jobs WHERE id=$1`, *job.RetryJobID))
		if err != nil {
			return scanJobData{}, err
		}
		if err = child.loadRequest(ctx, tx); err != nil {
			return scanJobData{}, err
		}
		if child.Retry, err = r.s.retryState(ctx, tx, child); err != nil {
			return scanJobData{}, err
		}
		return child, tx.Commit(ctx)
	}
	state, err := r.s.retryState(ctx, tx, job)
	if err != nil {
		return scanJobData{}, err
	}
	if state == nil || !state.Eligible {
		message := "이 스캔 작업의 원래 범위를 재시도할 수 없습니다. 새 스캔을 요청해 주세요."
		if state != nil && state.Reason == "root_verification_required" {
			message = "교체 폴더를 다시 확인해 주세요."
		}
		if state != nil && state.Reason == "source_changed" {
			message = "저장소 설정이 변경됐습니다. 새 스캔을 요청해 주세요."
		}
		return scanJobData{}, &coreHTTPError{http.StatusConflict, message}
	}
	if state.upstream {
		return scanJobData{}, errMediaLegacy
	}
	var active bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM scan_jobs WHERE library_id=$1 AND status IN ('queued','running'))`, library).Scan(&active); err != nil {
		return scanJobData{}, err
	}
	if active {
		return scanJobData{}, &coreHTTPError{409, "이 라이브러리에서 다른 스캔 또는 복구 작업이 진행 중입니다."}
	}
	child, err := insertQueuedScanRequest(ctx, tx, library, job.request.Operation, job.request.Fingerprint, &job.ID, scanManual)
	if err != nil {
		return scanJobData{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return scanJobData{}, err
	}
	r.notify()
	return child, nil
}

// Recheck inside the worker source snapshot and any publication transaction
// that holds the library lock. Queue submission alone cannot fence a later edit.
func fenceScanRetry(ctx context.Context, db scanRequestQuery, job, library string) error {
	if job == "" {
		return nil
	}
	var fingerprint string
	err := db.QueryRow(ctx, `SELECT source_fingerprint FROM scan_job_requests WHERE job_id=$1 AND retry_of IS NOT NULL`, job).Scan(&fingerprint)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	scope, err := readScanSourceScope(ctx, db, library)
	if err != nil {
		return err
	}
	if scope.fingerprint != fingerprint {
		return scanCategorize(scanSourceChanged, &coreHTTPError{409, "저장소 설정이 변경됐습니다. 새 스캔을 요청해 주세요."})
	}
	return nil
}

func (s *server) decorateScanJob(ctx context.Context, db scanRequestQuery, job *scanJobData) error {
	if err := job.loadRequest(ctx, db); err != nil {
		return err
	}
	var err error
	job.Retry, err = s.retryState(ctx, db, *job)
	return err
}
