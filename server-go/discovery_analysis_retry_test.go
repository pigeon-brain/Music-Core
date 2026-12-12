package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAnalysisRetryHTTPPostgres(t *testing.T) {
	ctx, s, _ := scanJobsPostgresFixture(t)
	bundle, err := standaloneUpgradeBundleRead()
	if err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, s.pool, bundle.Steps[len(bundle.Steps)-1].SQL)
	cfg := s.pool.Config().Copy()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s.pool, s.upstream, s.proxy = pool, nil, nil

	var failure atomic.Int32
	var mode atomic.Int32
	var calls, posts atomic.Int32
	const privateTask = "503feab3-2757-4769-ade9-14cd0db11961"
	const privateValue = "synthetic-upstream-private-value"
	failure.Store(1)
	firstSent := make(chan struct{})
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		probeCtx, stop := context.WithTimeout(r.Context(), 500*time.Millisecond)
		defer stop()
		lease, err := pool.Acquire(probeCtx)
		if err != nil {
			t.Error("provider request began with a database lease held")
			w.WriteHeader(500)
			return
		}
		lease.Release()
		if r.Header.Get("Authorization") != "Bearer "+analysisTestToken {
			t.Error("configured provider credential missing")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/active_tasks":
			io.WriteString(w, "{}")
		case "GET /api/last_task":
			fmt.Fprintf(w, `{"task_id":"503feab3-2757-4769-ade9-%012d","task_type":"main_analysis","status":"FAIL"}`, failure.Load())
		case "POST /api/analysis/start":
			body, _ := io.ReadAll(r.Body)
			if string(body) != "{}" || r.Header.Get("Idempotency-Key") != "" || r.URL.RawQuery != "" {
				t.Error("engine start request was not limited to configured defaults")
			}
			posts.Add(1)
			switch mode.Load() {
			case 0:
				close(firstSent)
				<-release
				fallthrough
			case 4:
				w.WriteHeader(http.StatusAccepted)
				fmt.Fprintf(w, `{"task_id":%q,"task_type":"main_analysis","status":"NEW","private":%q}`, privateTask, privateValue)
			case 1:
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close() // The engine started but its response was lost.
			case 2:
				w.WriteHeader(http.StatusConflict)
				io.WriteString(w, `{"error_code":1201}`)
			case 3:
				w.WriteHeader(http.StatusAccepted)
				io.WriteString(w, `{"task_id":"invalid","task_type":"main_analysis","status":"NEW"}`)
			}
		case "GET /api/status/" + privateTask:
			fmt.Fprintf(w, `{"task_id":%q,"task_type_from_db":"main_analysis","state":"SUCCESS","details":{"log":[%q]}}`, privateTask, privateValue)
		default:
			t.Errorf("unexpected provider route %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	connect := func(server *server, base string) *audioMuseProvider {
		p, err := newAudioMuseProvider(base, analysisTestToken, "synthetic-core")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.close)
		server.discovery = &discoveryRuntime{provider: p}
		return p
	}
	provider := connect(s, upstream.URL)
	request := func(target *server, method, path, token, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		target.ServeHTTP(w, r)
		raw := w.Body.String()
		if strings.Contains(raw, privateTask) || strings.Contains(raw, privateValue) || strings.Contains(raw, analysisTestToken) {
			t.Error("private provider data in response")
		}
		return w.Code, raw
	}
	command := func(n int) string { return fmt.Sprintf("ea90a019-e57b-4680-971d-%012d", n) }
	body := func(n int, version string) string {
		return fmt.Sprintf(`{"command_id":%q,"failure_version":%q}`, command(n), version)
	}
	call := func(target *server, method, path, body string, want int) string {
		t.Helper()
		code, raw := request(target, method, path, scanJobsRuntimeAdmin, body)
		if code != want {
			t.Fatalf("%s %s: %d %s", method, path, code, raw)
		}
		return raw
	}
	expect := func(raw, state, id string) {
		t.Helper()
		var result analysisRetryEnvelope
		if json.Unmarshal([]byte(raw), &result) != nil || !result.Configured || result.Scope != "engine" ||
			result.Receipt == nil || result.Receipt.State != state || result.Receipt.CommandID != id {
			t.Fatalf("unexpected receipt: %s", raw)
		}
	}
	fresh := func() string {
		t.Helper()
		provider.invalidateAnalysisStatus()
		var status analysisStatus
		raw := call(s, http.MethodGet, "/api/discovery/analysis-status", "", 200)
		if json.Unmarshal([]byte(raw), &status) != nil || status.State != "failed" || len(status.FailureVersion) != 64 {
			t.Fatalf("missing failure proof: %s", raw)
		}
		return status.FailureVersion
	}

	if status, _ := request(s, http.MethodGet, analysisRetryPath, "invalid", ""); status != 401 {
		t.Fatalf("anonymous receipt status: %d", status)
	}
	if status, _ := request(s, http.MethodPost, analysisRetryPath, scanJobsRuntimeReader, "{}"); status != 403 {
		t.Fatalf("unauthorized submission: %d", status)
	}
	if calls.Load() != 0 {
		t.Fatal("unauthorized access contacted engine")
	}

	v1 := fresh()
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := httptest.NewRequest(http.MethodPost, analysisRetryPath, strings.NewReader(body(1, v1)))
		r.Header.Set("Authorization", "Bearer "+scanJobsRuntimeAdmin)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		firstDone <- w
	}()
	select {
	case <-firstSent:
	case <-time.After(4 * time.Second):
		close(release)
		t.Fatal("first request did not reach the engine")
	}
	func() {
		defer close(release)
		expect(call(s, http.MethodGet, analysisRetryPath, "", 200), "pending", command(1))
		expect(call(s, http.MethodPost, analysisRetryPath, body(1, v1), 200), "pending", command(1))
		call(s, http.MethodPost, analysisRetryPath, body(2, v1), 409)
	}()
	first := <-firstDone
	if first.Code != 202 || strings.Contains(first.Body.String(), privateTask) {
		t.Fatal("initial response did not securely acknowledge the confirmed task")
	}
	expect(first.Body.String(), "queued", command(1))
	expect(call(s, http.MethodGet, analysisRetryPath+"/"+command(1), "", 200), "complete", command(1))

	mode.Store(1)
	failure.Store(2)
	v2 := fresh()
	expect(call(s, http.MethodPost, analysisRetryPath, body(3, v2), 202), "unconfirmed", command(3))
	reopened := newServer(pool, scanJobsRuntimeAdmin, nil)
	connect(reopened, upstream.URL)
	expect(call(reopened, http.MethodGet, analysisRetryPath, "", 200), "unconfirmed", command(3))
	expect(call(reopened, http.MethodPost, analysisRetryPath, body(3, v2), 200), "unconfirmed", command(3))
	call(reopened, http.MethodPost, analysisRetryPath, body(4, v2), 409)

	failure.Store(3)
	v3 := fresh()
	scanJobsSQL(t, ctx, pool, `INSERT INTO analysis_retry_receipts
		(command_id,owner_id,provider_key,failure_version,state,created_at)
		VALUES($1,'owner',$2,$3,'pending',now()-interval '1 minute')`, command(5), provider.analysisProviderKey(), v3)
	expect(call(reopened, http.MethodGet, analysisRetryPath+"/"+command(5), "", 200), "unconfirmed", command(5))
	call(reopened, http.MethodPost, analysisRetryPath, body(6, v3), 409)

	failure.Store(4)
	v4 := fresh()
	mode.Store(2)
	expect(call(reopened, http.MethodPost, analysisRetryPath, body(7, v4), 202), "rejected", command(7))
	expect(call(reopened, http.MethodPost, analysisRetryPath, body(7, v4), 200), "rejected", command(7))
	mode.Store(3)
	expect(call(reopened, http.MethodPost, analysisRetryPath, body(8, v4), 202), "unconfirmed", command(8))
	call(reopened, http.MethodPost, analysisRetryPath, body(9, v4), 409)
	if posts.Load() != 4 {
		t.Fatalf("unexpected start transmissions: %d", posts.Load())
	}

	connect(reopened, upstream.URL+"/second-engine")
	raw := call(reopened, http.MethodGet, analysisRetryPath, "", 200)
	var envelope analysisRetryEnvelope
	if json.Unmarshal([]byte(raw), &envelope) != nil || envelope.Receipt != nil {
		t.Fatal("receipt crossed provider boundary")
	}
	call(reopened, http.MethodGet, analysisRetryPath+"/"+command(8), "", 404)
}
