package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

//go:embed api_routes_fixture.json
var originalAPIRoutes []byte

func TestOriginalAPIContractStandaloneAdmin(t *testing.T) {
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	s, err := newStandaloneServer(ctx, pool, "synthetic-admin-token", standaloneSettings{
		transcode:    transcodeConfig{Directory: filepath.Join(cache, "transcodes"), Binary: "ffmpeg", CacheBytes: 16 << 20, MaxJobs: 2},
		offlineBytes: 64 << 20, artworkDirectory: filepath.Join(cache, "artwork"), artworkBytes: 16 << 20, artworkJobs: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.closeRuntime)
	// A real scoped reader is denied even when the original schema itself
	// contains no private configuration. Revocation uses the current DB.
	digest := sha256.Sum256([]byte("synthetic-reader-token"))
	scanJobsSQL(t, ctx, pool, `INSERT INTO api_tokens(id,digest,user_id,library_ids,revoked) VALUES('synthetic-reader',$1,'reader','[]',false)`, hex.EncodeToString(digest[:]))
	for _, c := range []struct {
		method, token string
		status        int
	}{
		{"GET", "", 401}, {"GET", "Bearer invalid", 401},
		{"GET", "Bearer synthetic-reader-token", 403},
		{"GET", "Bearer synthetic-admin-token", 200},
		{"POST", "Bearer synthetic-admin-token", 405},
	} {
		request := httptest.NewRequest(c.method, "/api/openapi.json", nil)
		request.Header.Set("Authorization", c.token)
		response := httptest.NewRecorder()
		s.ServeHTTP(response, request)
		if response.Code != c.status {
			t.Fatalf("schema boundary got %d, want %d", response.Code, c.status)
		}
		if c.status == 200 {
			if response.Header().Get("Cache-Control") != "no-store" || !bytes.Equal(bytes.TrimSpace(response.Body.Bytes()), bytes.TrimSpace(originalAPIContract)) {
				t.Fatal("schema changed or was cacheable")
			}
		}
	}
	var schema struct{ Paths map[string]json.RawMessage }
	if err := json.Unmarshal(originalAPIContract, &schema); err != nil {
		t.Fatal(err)
	}
	var routes []struct {
		Path    string
		Methods []string
		Schema  bool
	}
	if err := json.Unmarshal(originalAPIRoutes, &routes); err != nil {
		t.Fatal(err)
	}
	for _, r := range routes {
		if r.Schema && schema.Paths[r.Path] == nil {
			t.Fatalf("generated public route missing from schema: %s", r.Path)
		}
	}
	if len(schema.Paths) == 0 {
		t.Fatal("empty public schema")
	}
}
