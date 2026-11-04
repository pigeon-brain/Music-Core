package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestLibraryRootDiagnostics(t *testing.T) {
	root, directory := scanIntegrationRoot(t)
	if got := libraryRootStatus(directory, root.identity); got != "accessible" {
		t.Fatal(got)
	}
	if got := libraryRootStatus(directory, "old-mount"); got != "identity_changed" {
		t.Fatal(got)
	}
	if got := libraryRootStatus(filepath.Join(directory, "not-there"), root.identity); got != "unreachable" {
		t.Fatal(got)
	}
	if got := libraryRootStatus("navidrome:synthetic", ""); got != "remote" {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(directory, "original.txt"), []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	_ = libraryRootStatus(directory, root.identity)
	if raw, err := os.ReadFile(filepath.Join(directory, "original.txt")); err != nil || string(raw) != "unchanged" {
		t.Fatal("diagnostic changed original")
	}
}

func TestLibraryDiagnosticsPostgres(t *testing.T) {
	ctx, s, fixture := scanJobsPostgresFixture(t)
	s.upstream, s.proxy = nil, nil
	s.lifecycle = &standaloneLifecycle{ctx: ctx}
	root, directory := scanIntegrationRoot(t)
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET root=$1,root_identity=$2,status='unavailable' WHERE id=$3`, directory, root.identity, fixture.SecondLibraryID)
	scanJobsSQL(t, ctx, s.pool, `CREATE TABLE file_assets(id varchar PRIMARY KEY,library_id varchar NOT NULL,status varchar NOT NULL,relative_path text NOT NULL,tags jsonb NOT NULL,size text NOT NULL)`)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO file_assets SELECT 'missing-'||n,$1,'missing','album/'||lpad(n::text,3,'0')||'.flac','{"title":"복구 日本"}', '42' FROM generate_series(1,55) n`, fixture.SecondLibraryID)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO file_assets VALUES('ok',$1,'available','ok.flac','{}','10')`, fixture.SecondLibraryID)
	path := "/api/libraries/" + fixture.SecondLibraryID + "/diagnostics"
	check := func(url, token string, want int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, url, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d %s", url, w.Code, w.Body.String())
		}
		var value map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	check(path, "", 401)
	check(path, scanJobsRuntimeReader, 403)
	value := check(path, scanJobsRuntimeAdmin, 200)
	if value["root_status"] != "accessible" || value["missing"] != float64(55) || len(value["items"].([]any)) != 50 {
		t.Fatalf("bad diagnostic: %v", value)
	}
	page := check(path+"?offset=50", scanJobsRuntimeAdmin, 200)
	if len(page["items"].([]any)) != 5 {
		t.Fatal("pagination lost missing rows")
	}
	check(path+"?offset=-1", scanJobsRuntimeAdmin, 422)
	check(path+"?offset=0&offset=50", scanJobsRuntimeAdmin, 422)
	check("/api/libraries/not-there/diagnostics", scanJobsRuntimeAdmin, 404)
	status := check("/api/status", scanJobsRuntimeAdmin, 200)
	if status["storage"].(map[string]any)["state"] != "degraded" {
		t.Fatal("unavailable storage was reported ready")
	}
	// Diagnosing the new root must not silently accept it or rewrite missing rows.
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET root_identity='before-volume-replacement' WHERE id=$1`, fixture.SecondLibraryID)
	if check(path, scanJobsRuntimeAdmin, 200)["root_status"] != "identity_changed" {
		t.Fatal("changed mount was accepted")
	}
	var missing int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM file_assets WHERE status='missing'`).Scan(&missing); err != nil || missing != 55 {
		t.Fatal("diagnosis changed catalog")
	}
}
