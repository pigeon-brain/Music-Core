package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAnalysisRetryBrowserPostgres(t *testing.T) {
	node := os.Getenv("MUSIC_GO_ANALYSIS_RETRY_BROWSER_NODE")
	if node == "" {
		t.Skip("requires Node and Playwright via MUSIC_GO_ANALYSIS_RETRY_BROWSER_NODE")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	reader := sha256.Sum256([]byte(scanJobsRuntimeReader))
	scanJobsSQL(t, ctx, pool, `INSERT INTO api_tokens(id,digest,user_id,library_ids,revoked)
		VALUES('synthetic-reader',$1,'reader','[]',false)`, hex.EncodeToString(reader[:]))
	core := newServer(pool, scanJobsRuntimeAdmin, nil)
	core.lifecycle = &standaloneLifecycle{ctx: ctx}

	const privateValue = "synthetic-engine-private-detail"
	const privateTask = "b0763817-2c06-4c65-ae85-19cbf1367c01"
	var phase, enginePosts, corePosts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+analysisTestToken {
			t.Error("wrong engine authorization")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/active_tasks":
			if phase.Load() == 2 {
				w.WriteHeader(http.StatusBadGateway)
			}
			io.WriteString(w, "{}")
		case "GET /api/last_task":
			failure := phase.Load()
			if failure == 4 {
				failure = 3 // Revalidate the same failed job after a definite rejection.
			}
			fmt.Fprintf(w, `{"task_id":"6aab8aaf-425f-458f-abc1-%012d","task_type":"main_analysis","status":"FAIL"}`, failure)
		case "POST /api/analysis/start":
			enginePosts.Add(1)
			body, _ := io.ReadAll(r.Body)
			if string(body) != "{}" || r.URL.RawQuery != "" {
				t.Error("unexpected analysis override")
			}
			switch phase.Load() {
			case 3:
				w.WriteHeader(http.StatusConflict)
				io.WriteString(w, `{"error_code":1201,"message":"`+privateValue+`"}`)
			case 5:
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close()
			case 1, 4, 6:
				w.WriteHeader(http.StatusAccepted)
				fmt.Fprintf(w, `{"task_id":%q,"task_type":"main_analysis","status":"NEW"}`, privateTask)
			default:
				t.Error("unavailable engine unexpectedly received a start")
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		case "GET /api/status/" + privateTask:
			fmt.Fprintf(w, `{"task_id":%q,"task_type_from_db":"main_analysis","state":"SUCCESS","details":%q}`, privateTask, privateValue)
		default:
			t.Error("unexpected engine endpoint")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	provider, err := newAudioMuseProvider(upstream.URL, analysisTestToken, "synthetic-core")
	if err != nil {
		t.Fatal(err)
	}
	defer provider.close()
	core.discovery = &discoveryRuntime{provider: provider}

	httpCore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/__test/phase":
			next, err := strconv.Atoi(r.URL.Query().Get("value"))
			if r.Method != http.MethodGet || err != nil || next < 1 || next > 7 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			phase.Store(int32(next))
			// Phase 2 simulates engine failure after obtaining the same failure
			// proof. Phase 7 installs the fresh proof used for that attempt.
			if next != 2 {
				provider.invalidateAnalysisStatus()
			}
			fmt.Fprintf(w, `{"core_posts":%d,"engine_posts":%d}`, corePosts.Load(), enginePosts.Load())
		case "/api/status", "/api/discovery/analysis-status", analysisRetryPath:
			if r.URL.Path == analysisRetryPath && r.Method == http.MethodPost {
				corePosts.Add(1)
			}
			core.ServeHTTP(w, r)
		default:
			t.Error("browser touched an unrelated endpoint")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer httpCore.Close()

	browserCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(browserCtx, node, "tests/analysis-retry-live-browser-check.mjs")
	cmd.Dir = "../controller"
	cmd.Env = append(os.Environ(), "MUSIC_GO_ANALYSIS_RETRY_ORIGIN="+httpCore.URL,
		"MUSIC_GO_ANALYSIS_RETRY_READER="+scanJobsRuntimeReader,
		"MUSIC_GO_ANALYSIS_RETRY_OWNER="+scanJobsRuntimeAdmin)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("browser checks failed: %v\n%s", err, output)
	}
	t.Log(strings.TrimSpace(string(output)))
	if corePosts.Load() != 6 || enginePosts.Load() != 5 {
		t.Fatalf("wrong start totals: Core %d, engine %d", corePosts.Load(), enginePosts.Load())
	}
}
