package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTrackAnalysisBrowserPostgres(t *testing.T) {
	node := os.Getenv("MUSIC_GO_TRACK_ANALYSIS_BROWSER_NODE")
	if node == "" {
		t.Skip("requires Node and Playwright via MUSIC_GO_TRACK_ANALYSIS_BROWSER_NODE")
	}
	ctx, core, fixture := scanJobsPostgresFixture(t)
	scanJobsSQL(t, ctx, core.pool, `CREATE TABLE file_assets(id varchar PRIMARY KEY,library_id varchar NOT NULL,
 content_hash varchar NOT NULL DEFAULT 'synthetic-old',size varchar NOT NULL DEFAULT '4',
 mtime_ns varchar NOT NULL DEFAULT '1',added_at varchar NOT NULL DEFAULT '1',status varchar NOT NULL DEFAULT 'available');
 CREATE TABLE remote_assets(asset_id varchar PRIMARY KEY,source_id varchar,revision varchar);
 UPDATE libraries SET status='complete';`)
	const unavailable = "f0000000-0000-4000-8000-000000000004"
	const changing = "f0000000-0000-4000-8000-000000000005"
	scanJobsSQL(t, ctx, core.pool, `INSERT INTO file_assets(id,library_id) VALUES($1,$6),($2,$6),($3,$7),($4,$6),($5,$6)`,
		syntheticAnalyzed, syntheticPending, syntheticForeign, unavailable, changing, fixture.LibraryID, fixture.SecondLibraryID)
	var providerCalls, requestCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		providerCalls.Add(1)
		id := r.URL.Query().Get("ids")
		if r.Method != http.MethodGet || r.URL.Path != "/api/sync" ||
			r.Header.Get("Authorization") != "Bearer "+analysisTestToken ||
			r.URL.Query().Get("server") != "synthetic-core" || r.URL.Query().Get("include_embeddings") != "true" {
			t.Error("unexpected provider request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch id {
		case syntheticPending:
			_, _ = w.Write([]byte(`{"tracks":[]}`))
			return
		case unavailable:
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("synthetic-provider-private-error"))
			return
		case changing:
			if _, err := core.pool.Exec(r.Context(), `UPDATE file_assets SET content_hash=content_hash||'x' WHERE id=$1`, id); err != nil {
				t.Error("synthetic revision change failed")
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		case syntheticAnalyzed, syntheticForeign:
		default:
			t.Error("request disclosed an unknown asset to the provider")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tracks": []map[string]string{{
			"id": id, "embedding": syntheticTrackVector(.125), "title": "synthetic-provider-private-title",
		}}})
	}))
	defer upstream.Close()
	provider, err := newAudioMuseProvider(upstream.URL, analysisTestToken, "synthetic-core")
	if err != nil {
		t.Fatal(err)
	}
	defer provider.close()
	core.upstream, core.proxy = nil, nil
	core.discovery = &discoveryRuntime{provider: provider}
	httpCore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/discovery/track-analysis" {
			t.Error("browser touched an unrelated Core endpoint")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		requestCalls.Add(1)
		core.ServeHTTP(w, r)
	}))
	defer httpCore.Close()

	cmd := exec.CommandContext(ctx, node, "tests/track-analysis-live-browser-check.mjs")
	cmd.Dir = "../controller"
	cmd.Env = append(os.Environ(), "MUSIC_GO_TRACK_ANALYSIS_ORIGIN="+httpCore.URL,
		"MUSIC_GO_TRACK_ANALYSIS_READER="+scanJobsRuntimeReader, "MUSIC_GO_TRACK_ANALYSIS_OWNER="+scanJobsRuntimeAdmin)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("browser checks failed: %v\n%s", err, output)
	}
	t.Log(strings.TrimSpace(string(output)))
	if ctx.Err() != nil && ctx.Err() != context.Canceled {
		t.Fatal("browser fixture timed out")
	}
	if requestCalls.Load() != 16 || providerCalls.Load() != 12 {
		t.Fatalf("wrong request totals: Core %d, provider %d", requestCalls.Load(), providerCalls.Load())
	}
}
