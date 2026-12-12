package main

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	analysisStatusTTL      = 10 * time.Second
	analysisStatusTimeout  = 3 * time.Second
	analysisStatusMaxBytes = 1 << 20
)

type analysisStatus struct {
	Configured     bool     `json:"configured"`
	Provider       string   `json:"provider"`
	Scope          string   `json:"scope"`
	State          string   `json:"state"`
	CheckedAt      string   `json:"checked_at"`
	Reason         string   `json:"reason,omitempty"`
	Progress       *float64 `json:"progress,omitempty"`
	FailureVersion string   `json:"failure_version,omitempty"`
}

func newAnalysisStatus(configured bool, state, reason string) analysisStatus {
	return analysisStatus{Configured: configured, Provider: "audiomuse", Scope: "engine",
		State: state, Reason: reason, CheckedAt: playbackStamp(time.Now())}
}

type analysisStatusCache struct {
	mu      sync.Mutex
	value   analysisStatus
	expires time.Time
	pending chan struct{}
}

func (p *audioMuseProvider) analysisStatus(ctx context.Context) analysisStatus {
	for {
		p.analysis.mu.Lock()
		if time.Now().Before(p.analysis.expires) {
			value := p.analysis.value
			p.analysis.mu.Unlock()
			return value
		}
		pending := p.analysis.pending
		if pending == nil {
			pending = make(chan struct{})
			p.analysis.pending = pending
			go p.refreshAnalysisStatus(context.WithoutCancel(ctx), pending)
		}
		p.analysis.mu.Unlock()
		select {
		case <-ctx.Done():
			return newAnalysisStatus(true, "unavailable", "provider_unreachable")
		case <-pending:
		}
	}
}

// A bounded refresh is shared across authorized callers. Canceling one reader
// must not cancel the check for the others or poison the short-lived cache.
func (p *audioMuseProvider) refreshAnalysisStatus(parent context.Context, pending chan struct{}) {
	ctx, cancel := context.WithTimeout(parent, analysisStatusTimeout)
	defer cancel()
	value := p.fetchAnalysisStatus(ctx)
	p.analysis.mu.Lock()
	defer p.analysis.mu.Unlock()
	p.analysis.value = value
	p.analysis.expires = time.Now().Add(analysisStatusTTL)
	p.analysis.pending = nil
	close(pending)
}

type upstreamAnalysisTask struct {
	id, kind, status string
	progress         *float64
	empty            bool
}

func (p *audioMuseProvider) getAnalysisTask(ctx context.Context, endpoint string) (task upstreamAnalysisTask, failure string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.transport.base+endpoint, nil)
	if err != nil {
		return task, "provider_unreachable"
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Accept", "application/json")
	response, err := p.transport.client.Do(req)
	if err != nil {
		return task, "provider_unreachable"
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return task, "provider_rejected"
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, analysisStatusMaxBytes+1))
	if err != nil {
		return task, "provider_unreachable"
	}
	var fields map[string]json.RawMessage
	if len(raw) > analysisStatusMaxBytes || json.Unmarshal(raw, &fields) != nil || fields == nil {
		return task, "invalid_response"
	}
	task.empty = len(fields) == 0
	if task.empty {
		return task, ""
	}
	if json.Unmarshal(fields["status"], &task.status) != nil || task.status == "" {
		return task, "invalid_response"
	}
	if endpoint == "/api/last_task" && task.status == "NO_PREVIOUS_MAIN_TASK" {
		task.empty = true
		return task, ""
	}
	if json.Unmarshal(fields["task_id"], &task.id) != nil || task.id == "" ||
		json.Unmarshal(fields["task_type"], &task.kind) != nil || task.kind == "" {
		return task, "invalid_response"
	}
	var progress *float64
	if json.Unmarshal(fields["progress"], &progress) == nil && progress != nil &&
		!math.IsNaN(*progress) && !math.IsInf(*progress, 0) && *progress >= 0 && *progress <= 100 {
		task.progress = progress
	}
	return task, ""
}

func (p *audioMuseProvider) fetchAnalysisStatus(ctx context.Context) analysisStatus {
	task, failure := p.getAnalysisTask(ctx, "/api/active_tasks")
	if failure != "" {
		return newAnalysisStatus(true, "unavailable", failure)
	}
	active := !task.empty
	if !active {
		task, failure = p.getAnalysisTask(ctx, "/api/last_task")
		if failure != "" {
			return newAnalysisStatus(true, "unavailable", failure)
		}
	}
	if task.empty || task.kind != "main_analysis" {
		return newAnalysisStatus(true, "unknown", "no_analysis_task")
	}

	state := ""
	switch {
	case active && task.status == "NEW":
		state = "queued"
	case active && task.status == "RUNNING":
		state = "running"
	case !active && task.status == "SUCCESS":
		state = "complete"
	case !active && task.status == "FAIL":
		state = "failed"
	}
	if state == "" {
		// An archived task, or a task that appeared between the active and
		// latest requests, does not establish a current analysis state.
		return newAnalysisStatus(true, "unknown", "no_analysis_task")
	}
	value := newAnalysisStatus(true, state, "")
	value.Progress = task.progress
	if state == "failed" {
		value.FailureVersion = p.analysisFailureVersion(task)
	}
	return value
}

func (p *audioMuseProvider) invalidateAnalysisStatus() {
	p.analysis.mu.Lock()
	defer p.analysis.mu.Unlock()
	p.analysis.expires = time.Time{}
}

func (s *server) analysisAdmin(ctx context.Context, authorization string) (principal, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return principal{}, err
	}
	defer tx.Rollback(ctx)
	return s.authenticateAdmin(ctx, tx, authorization)
}

func (s *server) serveAnalysisStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		detail(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if _, err := s.analysisAdmin(ctx, r.Header.Get("Authorization")); err != nil {
		writeCoreFailure(w, r, err, "분석 상태를 확인할 수 없습니다.")
		return
	}
	if r.URL.RawQuery != "" {
		detail(w, http.StatusUnprocessableEntity, "분석 상태 조회는 쿼리 매개변수를 받지 않습니다.")
		return
	}
	value := newAnalysisStatus(false, "unavailable", "not_configured")
	if provider := s.analysisProvider(); provider != nil {
		value = provider.analysisStatus(ctx)
		if value.FailureVersion != "" && !s.analysisRetrySchemaReady(ctx) {
			value.FailureVersion = ""
		}
	}
	_ = json.NewEncoder(w).Encode(value)
}
