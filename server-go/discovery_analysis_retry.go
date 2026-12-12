package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const analysisRetryPath = "/api/discovery/analysis-retries"
const analysisRetryPendingFor = 15 * time.Second

type analysisRetryReceipt struct {
	CommandID      string     `json:"command_id"`
	FailureVersion string     `json:"failure_version"`
	State          string     `json:"state"`
	Reason         string     `json:"reason,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	CheckedAt      *time.Time `json:"checked_at,omitempty"`
	taskID         string
}

type analysisRetryEnvelope struct {
	Configured bool                  `json:"configured"`
	Scope      string                `json:"scope"`
	Receipt    *analysisRetryReceipt `json:"receipt"`
}

type analysisRetryInput struct {
	CommandID      string `json:"command_id"`
	FailureVersion string `json:"failure_version"`
}

func (s *server) analysisProvider() *audioMuseProvider {
	if s.discovery == nil {
		return nil
	}
	provider, _ := s.discovery.provider.(*audioMuseProvider)
	return provider
}

func (s *server) analysisRetrySchemaReady(ctx context.Context) bool {
	_, err := s.pool.Exec(ctx, `SELECT command_id, owner_id, provider_key, failure_version,
		state, reason, task_id, created_at, checked_at FROM analysis_retry_receipts LIMIT 0`)
	return err == nil
}

func (s *server) readAnalysisRetry(ctx context.Context, owner, provider, command string) (*analysisRetryReceipt, error) {
	const selectReceipt = `SELECT command_id, failure_version, state, COALESCE(reason,''), created_at,
		checked_at, COALESCE(task_id,'') FROM analysis_retry_receipts WHERE owner_id=$1 AND provider_key=$2`
	row := s.pool.QueryRow
	var result pgx.Row
	if command == "" {
		result = row(ctx, selectReceipt+` ORDER BY created_at DESC, command_id DESC LIMIT 1`, owner, provider)
	} else {
		result = row(ctx, selectReceipt+` AND command_id=$3`, owner, provider, command)
	}
	return scanAnalysisRetry(result)
}

func scanAnalysisRetry(row pgx.Row) (*analysisRetryReceipt, error) {
	v := new(analysisRetryReceipt)
	err := row.Scan(&v.CommandID, &v.FailureVersion, &v.State, &v.Reason, &v.CreatedAt, &v.CheckedAt, &v.taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return v, err
}

func writeAnalysisRetry(w http.ResponseWriter, status int, value analysisRetryEnvelope) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func rejectAnalysisRetry(w http.ResponseWriter, status int, reason string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"reason": reason})
}

func (s *server) serveAnalysisRetry(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 9*time.Second)
	defer cancel()
	actor, err := s.analysisAdmin(ctx, r.Header.Get("Authorization"))
	if err != nil {
		writeCoreFailure(w, r, err, "분석 요청을 확인할 수 없습니다.")
		return
	}
	if r.URL.RawQuery != "" {
		rejectAnalysisRetry(w, http.StatusUnprocessableEntity, "invalid_request")
		return
	}
	base := r.URL.Path == analysisRetryPath
	command := ""
	if !base {
		command = strings.ToLower(strings.TrimPrefix(r.URL.Path, analysisRetryPath+"/"))
		if !validUUID(command) {
			rejectAnalysisRetry(w, http.StatusNotFound, "receipt_not_found")
			return
		}
	}
	if r.Method != http.MethodGet && (!base || r.Method != http.MethodPost) {
		w.Header().Set("Allow", http.MethodGet)
		if base {
			w.Header().Set("Allow", "GET, POST")
		}
		rejectAnalysisRetry(w, http.StatusMethodNotAllowed, "invalid_request")
		return
	}
	p := s.analysisProvider()
	value := analysisRetryEnvelope{Configured: p != nil, Scope: "engine"}
	if p == nil {
		if r.Method == http.MethodPost {
			rejectAnalysisRetry(w, http.StatusServiceUnavailable, "not_configured")
		} else if !base {
			rejectAnalysisRetry(w, http.StatusNotFound, "receipt_not_found")
		} else {
			writeAnalysisRetry(w, http.StatusOK, value)
		}
		return
	}
	if !s.analysisRetrySchemaReady(ctx) {
		rejectAnalysisRetry(w, http.StatusServiceUnavailable, "retry_unavailable")
		return
	}
	if r.Method == http.MethodPost {
		s.startAnalysisRetry(ctx, w, r, p, actor.User, value)
		return
	}
	receipt, err := s.readAnalysisRetry(ctx, actor.User, p.analysisProviderKey(), command)
	switch {
	case err != nil:
		rejectAnalysisRetry(w, http.StatusServiceUnavailable, "retry_unavailable")
	case !base && receipt == nil:
		rejectAnalysisRetry(w, http.StatusNotFound, "receipt_not_found")
	default:
		value.Receipt = s.checkAnalysisRetry(ctx, p, receipt)
		writeAnalysisRetry(w, http.StatusOK, value)
	}
}

func (s *server) startAnalysisRetry(ctx context.Context, w http.ResponseWriter, r *http.Request, p *audioMuseProvider, owner string, value analysisRetryEnvelope) {
	var input analysisRetryInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	inputErr := decoder.Decode(&input)
	_, hashErr := hex.DecodeString(input.FailureVersion)
	if inputErr != nil || decoder.Decode(new(any)) != io.EOF || !validUUID(input.CommandID) ||
		len(input.FailureVersion) != 64 || hashErr != nil || strings.ToLower(input.FailureVersion) != input.FailureVersion {
		rejectAnalysisRetry(w, http.StatusUnprocessableEntity, "invalid_request")
		return
	}
	input.CommandID = strings.ToLower(input.CommandID)
	provider := p.analysisProviderKey()
	if s.replayAnalysisRetry(ctx, w, p, owner, provider, input, value) {
		return
	}

	preflight, cancel := context.WithTimeout(ctx, analysisStatusTimeout)
	status := p.fetchAnalysisStatus(preflight)
	cancel()
	if status.State == "unavailable" {
		rejectAnalysisRetry(w, http.StatusServiceUnavailable, "provider_unreachable")
		return
	}
	if status.FailureVersion != input.FailureVersion {
		// A concurrent caller may have started the engine between our receipt
		// read and the fresh status check.
		if !s.replayAnalysisRetry(ctx, w, p, owner, provider, input, value) {
			rejectAnalysisRetry(w, http.StatusConflict, "stale_failure")
		}
		return
	}

	receipt, err := scanAnalysisRetry(s.pool.QueryRow(ctx, `INSERT INTO analysis_retry_receipts
		(command_id,owner_id,provider_key,failure_version,state,created_at)
		VALUES ($1,$2,$3,$4,'pending',clock_timestamp())
		ON CONFLICT (provider_key,failure_version) WHERE state <> 'rejected' DO NOTHING
		RETURNING command_id,failure_version,state,'',created_at,checked_at,''`,
		input.CommandID, owner, provider, input.FailureVersion))
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) && constraint.Code == "23505" {
		if !s.replayAnalysisRetry(ctx, w, p, owner, provider, input, value) {
			rejectAnalysisRetry(w, http.StatusConflict, "command_conflict")
		}
		return
	}
	if err != nil {
		rejectAnalysisRetry(w, http.StatusServiceUnavailable, "retry_unavailable")
		return
	}
	if receipt == nil {
		if !s.replayAnalysisRetry(ctx, w, p, owner, provider, input, value) {
			rejectAnalysisRetry(w, http.StatusConflict, "failure_already_requested")
		}
		return
	}
	// The INSERT has committed and released its connection. Losing the client
	// after this point cannot trigger redispatch or cancel receipt recording.
	dispatch, stop := context.WithTimeout(context.WithoutCancel(ctx), analysisStatusTimeout)
	code, accepted := p.callAnalysisRetry(dispatch, http.MethodPost, "/api/analysis/start")
	stop()
	p.invalidateAnalysisStatus()
	settle, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer done()
	state, reason, taskID := classifyAnalysisRetryStart(code, accepted)
	now := time.Now().UTC()
	_, err = s.pool.Exec(settle, `UPDATE analysis_retry_receipts
		SET state=$2,reason=NULLIF($3,''),task_id=NULLIF($4,''),checked_at=$5 WHERE command_id=$1 AND state='pending'`,
		input.CommandID, state, reason, taskID, now)
	if err == nil {
		receipt.State, receipt.Reason, receipt.CheckedAt, receipt.taskID = state, reason, &now, taskID
	}
	value.Receipt = receipt
	writeAnalysisRetry(w, http.StatusAccepted, value)
}

func (s *server) replayAnalysisRetry(ctx context.Context, w http.ResponseWriter, p *audioMuseProvider, owner, provider string, input analysisRetryInput, value analysisRetryEnvelope) bool {
	receipt, err := s.readAnalysisRetry(ctx, owner, provider, input.CommandID)
	switch {
	case err != nil:
		rejectAnalysisRetry(w, http.StatusServiceUnavailable, "retry_unavailable")
	case receipt == nil:
		return false
	case receipt.FailureVersion != input.FailureVersion:
		rejectAnalysisRetry(w, http.StatusConflict, "command_conflict")
	default:
		value.Receipt = s.checkAnalysisRetry(ctx, p, receipt)
		writeAnalysisRetry(w, http.StatusOK, value)
	}
	return true
}

func (s *server) checkAnalysisRetry(ctx context.Context, p *audioMuseProvider, v *analysisRetryReceipt) *analysisRetryReceipt {
	if v == nil {
		return nil
	}
	if v.State == "pending" && time.Since(v.CreatedAt) >= analysisRetryPendingFor {
		// An intent could survive a process exit before or after delivery.
		// Keep its unique fence and never use engine-wide events to resolve it.
		v.State, v.Reason = "unconfirmed", "request_unconfirmed"
		return v
	}
	if !validUUID(v.taskID) || v.State != "queued" && v.State != "running" {
		return v
	}
	check, cancel := context.WithTimeout(ctx, analysisStatusTimeout)
	defer cancel()
	code, task := p.callAnalysisRetry(check, http.MethodGet, "/api/status/"+v.taskID)
	next := ""
	if code == http.StatusOK && task.TaskID == v.taskID && task.DBType == "main_analysis" {
		next = analysisRetryTaskState(task.State)
	}
	now := time.Now().UTC()
	v.CheckedAt = &now
	if next == "" {
		v.State, v.Reason = "unavailable", "task_unavailable"
		return v
	}
	if v.State == "running" && next == "queued" {
		return v
	}
	if next != v.State {
		_, _ = s.pool.Exec(ctx, `UPDATE analysis_retry_receipts SET state=$2,checked_at=$3
			WHERE command_id=$1 AND task_id=$4 AND state=$5`, v.CommandID, next, now, v.taskID, v.State)
	}
	v.State = next
	return v
}

func classifyAnalysisRetryStart(code int, value analysisRetryUpstream) (state, reason, taskID string) {
	switch {
	case code == http.StatusAccepted && value.TaskType == "main_analysis" && value.Status == "NEW" && validUUID(value.TaskID):
		return "queued", "", value.TaskID
	case code == http.StatusConflict && value.ErrorCode == 1201:
		return "rejected", "engine_busy", ""
	case code == http.StatusUnauthorized && value.ErrorCode == 1005:
		return "rejected", "provider_rejected", ""
	default:
		return "unconfirmed", "request_unconfirmed", ""
	}
}

func analysisRetryTaskState(state string) string {
	switch state {
	case "NEW":
		return "queued"
	case "RUNNING":
		return "running"
	case "SUCCESS":
		return "complete"
	case "FAIL":
		return "failed"
	case "REVOKED":
		return "revoked"
	default:
		return ""
	}
}
