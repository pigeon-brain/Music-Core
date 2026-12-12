package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const analysisTestToken = "synthetic-audiomuse-status-token"

func TestAudioMuseAnalysisTaskStates(t *testing.T) {
	const empty = "{}"
	task := func(kind, status, progress string) string {
		return `{"task_id":"synthetic-private-task-id","task_type":"` + kind + `","status":"` + status + `",
 "progress":` + progress + `,"details":{"log":["synthetic-private-remote-detail"]}}`
	}
	tests := []struct {
		name, active, last, state, reason string
		calls                             int32
		progress                          *float64
	}{
		{"new", task("main_analysis", "NEW", "0"), "", "queued", "", 1, new(float64)},
		{"running", task("main_analysis", "RUNNING", "48.5"), "", "running", "", 1, ptrAnalysisNumber(48.5)},
		{"success", empty, task("main_analysis", "SUCCESS", "100"), "complete", "", 2, ptrAnalysisNumber(100)},
		{"failure", empty, task("main_analysis", "FAIL", "-1"), "failed", "", 2, nil},
		{"superseded", empty, task("main_analysis", "REVOKED", "100"), "unknown", "no_analysis_task", 2, nil},
		{"unrelated latest", empty, task("clustering", "SUCCESS", "100"), "unknown", "no_analysis_task", 2, nil},
		{"unrelated active", task("clustering", "RUNNING", "100"), task("main_analysis", "SUCCESS", "100"), "unknown", "no_analysis_task", 1, nil},
		{"task appeared between requests", empty, task("main_analysis", "NEW", "0"), "unknown", "no_analysis_task", 2, nil},
		{"no history", empty, `{"task_id":null,"task_type":null,"status":"NO_PREVIOUS_MAIN_TASK","details":{}}`, "unknown", "no_analysis_task", 2, nil},
		{"string progress", task("main_analysis", "RUNNING", `"20"`), "", "running", "", 1, nil},
		{"non-object", "null", "", "unavailable", "invalid_response", 1, nil},
		{"missing identity", `{"task_type":"main_analysis","status":"RUNNING"}`, "", "unavailable", "invalid_response", 1, nil},
		{"large response", strings.Repeat(" ", analysisStatusMaxBytes+1), "", "unavailable", "invalid_response", 1, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer "+analysisTestToken || r.Method != http.MethodGet || r.URL.RawQuery != "" {
					t.Error("provider request did not use the configured bearer and fixed GET")
				}
				switch r.URL.Path {
				case "/api/active_tasks":
					io.WriteString(w, test.active)
				case "/api/last_task":
					io.WriteString(w, test.last)
				default:
					t.Error("unexpected provider endpoint")
					w.WriteHeader(404)
				}
			}))
			defer upstream.Close()
			provider, err := newAudioMuseProvider(upstream.URL, analysisTestToken, "synthetic-core")
			if err != nil {
				t.Fatal(err)
			}
			defer provider.close()
			status := provider.analysisStatus(context.Background())
			cached := provider.analysisStatus(context.Background())
			if !reflect.DeepEqual(status, cached) || calls.Load() != test.calls {
				t.Fatalf("cache did not reuse one refresh: %d", calls.Load())
			}
			if !status.Configured || status.Provider != "audiomuse" || status.Scope != "engine" ||
				status.State != test.state || status.Reason != test.reason || !reflect.DeepEqual(status.Progress, test.progress) {
				t.Fatalf("unexpected status: %+v", status)
			}
			if _, err := time.Parse(time.RFC3339Nano, status.CheckedAt); err != nil {
				t.Fatalf("invalid check time: %v", err)
			}
		})
	}
}

func ptrAnalysisNumber(value float64) *float64 { return &value }

func TestAudioMuseAnalysisStatusHTTPPostgres(t *testing.T) {
	ctx, s, _ := scanJobsPostgresFixture(t)
	cfg := s.pool.Config().Copy()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s.pool, s.upstream, s.proxy = pool, nil, nil
	s.discovery = &discoveryRuntime{}
	var hits atomic.Int32
	var reject atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		probeCtx, stop := context.WithTimeout(r.Context(), 300*time.Millisecond)
		defer stop()
		lease, err := pool.Acquire(probeCtx)
		if err != nil {
			t.Error("provider call began before the authorization DB lease was released")
			w.WriteHeader(500)
			return
		}
		lease.Release()
		if reject.Load() {
			http.Redirect(w, r, "/do-not-follow", http.StatusFound)
			return
		}
		if r.URL.Path != "/api/active_tasks" {
			t.Error("non-empty active task must not request the latest task")
		}
		io.WriteString(w, `{"task_id":"synthetic-hidden-id","task_type":"main_analysis","status":"RUNNING",
 "progress":38,"status_message":"synthetic-hidden-message","details":{"log":["synthetic-hidden-log"]}}`)
	}))
	defer upstream.Close()
	provider, err := newAudioMuseProvider(upstream.URL, analysisTestToken, "synthetic-core")
	if err != nil {
		t.Fatal(err)
	}
	defer provider.close()

	read := func(method, token string, want int, query ...string) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/discovery/analysis-status"+strings.Join(query, ""), nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("status: %d headers: %v body: %s", w.Code, w.Header(), w.Body.String())
		}
		return w.Body.String()
	}
	var value analysisStatus
	raw := read(http.MethodGet, scanJobsRuntimeAdmin, 200)
	if json.Unmarshal([]byte(raw), &value) != nil || value.Configured || value.Reason != "not_configured" {
		t.Fatalf("unconfigured analysis status: %s", raw)
	}
	s.discovery.provider = provider
	read(http.MethodPost, scanJobsRuntimeAdmin, 405)
	read(http.MethodGet, "", 401)
	read(http.MethodGet, scanJobsRuntimeReader, 403)
	query := "?library_id=synthetic&asset_id=synthetic&server=synthetic"
	read(http.MethodGet, "", 401, query)
	read(http.MethodGet, scanJobsRuntimeReader, 403, query)
	read(http.MethodGet, scanJobsRuntimeAdmin, 422, query)
	if hits.Load() != 0 {
		t.Fatal("unauthorized request contacted the provider")
	}
	raw = read(http.MethodGet, scanJobsRuntimeAdmin, 200)
	var fields map[string]any
	if json.Unmarshal([]byte(raw), &fields) != nil || fields["state"] != "running" ||
		fields["progress"] != float64(38) || len(fields) != 6 || strings.Contains(raw, "synthetic") {
		t.Fatalf("unsafe public response: %s", raw)
	}
	read(http.MethodGet, scanJobsRuntimeReader, 403)
	if second := read(http.MethodGet, scanJobsRuntimeAdmin, 200); second != raw || hits.Load() != 1 {
		t.Fatal("cache leaked or repeated the provider request")
	}

	reject.Store(true)
	provider.analysis.mu.Lock()
	provider.analysis.expires = time.Time{}
	provider.analysis.mu.Unlock()
	raw = read(http.MethodGet, scanJobsRuntimeAdmin, 200)
	value = analysisStatus{}
	if json.Unmarshal([]byte(raw), &value) != nil || value.State != "unavailable" || value.Reason != "provider_rejected" || hits.Load() != 2 {
		t.Fatalf("upstream rejection or redirect followed: %s", raw)
	}
}
