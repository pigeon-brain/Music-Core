package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// This is one owner integration check: it uses the existing disposable shared
// schema fixture, starts the real owners, exercises the HTTP boundary, then
// verifies that cancellation releases ownership for a fresh process lifetime.
func TestStandaloneOwnerPostgres(t *testing.T) {
	if !transcodeSupported {
		t.Skip("standalone owner requires Linux FD adapters")
	}
	fixtureCtx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(fixtureCtx, pool); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(fixtureCtx)
	defer cancel()
	config := standaloneSettings{
		transcode:    transcodeConfig{Directory: filepath.Join(t.TempDir(), "transcodes"), Binary: "ffmpeg", CacheBytes: 16 << 20, MaxJobs: 2},
		offlineBytes: 64 << 20, artworkDirectory: filepath.Join(t.TempDir(), "artwork"), artworkBytes: 16 << 20, artworkJobs: 4,
	}
	s, err := newStandaloneServer(ctx, pool, "synthetic-standalone-owner-token", config)
	if err != nil {
		t.Fatalf("standalone startup failed: %v", err)
	}
	defer s.closeRuntime()
	if s.proxy != nil || s.upstream != nil || s.playback == nil || s.playback.transcode == nil || s.playback.autodj == nil || s.remote == nil || s.offline == nil || s.artwork == nil || s.discovery == nil || s.scans == nil || s.metadata == nil {
		t.Fatal("standalone startup did not connect the complete implemented runtime")
	}
	if second, err := newStandaloneServer(ctx, pool, "synthetic-standalone-owner-token", config); err == nil {
		second.closeRuntime()
		t.Fatal("a second standalone owner acquired the same database")
	}
	httpOwner := httptest.NewServer(s)
	defer httpOwner.Close()
	check := func(path string, status int) map[string]any {
		t.Helper()
		response, err := httpOwner.Client().Get(httpOwner.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			t.Fatalf("%s: got %d, want %d", path, response.StatusCode, status)
		}
		var body map[string]any
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	health := check("/health", http.StatusOK)
	if health["python_fallback"] != false || health["full_core_migrated"] != false || health["mode"] != "standalone-migration" {
		t.Fatal("standalone health claimed an unavailable migration capability")
	}
	check("/api/not-yet-migrated", http.StatusNotImplemented)
	standard := check("/rest/not-yet-migrated.view?f=json", http.StatusOK)
	if standard["subsonic-response"].(map[string]any)["status"] != "failed" {
		t.Fatal("standard route bypassed authentication")
	}
	check("/not-a-route", http.StatusNotFound)
	scanJobsSQL(t, fixtureCtx, pool, `ALTER TABLE source_playlist_links RENAME COLUMN source_revision TO synthetic_missing_revision`)
	check("/health", http.StatusServiceUnavailable)
	scanJobsSQL(t, fixtureCtx, pool, `ALTER TABLE source_playlist_links RENAME COLUMN synthetic_missing_revision TO source_revision`)
	check("/health", http.StatusOK)
	cancel()
	done := make(chan struct{})
	go func() { s.closeRuntime(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("standalone cancellation did not release its workers")
	}
	// Reacquiring the same cache/DB confirms lock and FD cleanup, including the
	// earlier failed second constructor. No legacy server has been started.
	restarted, err := newStandaloneServer(fixtureCtx, pool, "synthetic-standalone-owner-token", config)
	if err != nil {
		t.Fatalf("standalone restart failed: %v", err)
	}
	restarted.closeRuntime()
}

func TestStandaloneNoPythonBoundary(t *testing.T) {
	s := newServer(nil, "synthetic-standalone-owner-token", nil)
	for _, check := range []struct {
		path   string
		status int
	}{
		{"/api/not-yet-migrated", http.StatusNotImplemented},
		{"/rest/not-yet-migrated.view", http.StatusNotImplemented},
		{"/not-a-route", http.StatusNotFound},
		{"/health", http.StatusServiceUnavailable},
	} {
		response := httptest.NewRecorder()
		s.ServeHTTP(response, httptest.NewRequest(http.MethodGet, check.path, nil))
		if response.Code != check.status {
			t.Fatalf("%s: got %d, want %d", check.path, response.Code, check.status)
		}
	}
	if s.proxy != nil || s.upstream != nil {
		t.Fatal("standalone boundary constructed a legacy proxy")
	}
}
