package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestLibraryRootDiagnostics(t *testing.T) {
	root, directory := scanIntegrationRoot(t)
	if got, verify := libraryRootStatus(directory, root.identity); got != "accessible" || verify {
		t.Fatal(got)
	}
	if got, verify := libraryRootStatus(directory, "old-mount"); got != "identity_changed" || verify {
		t.Fatal(got)
	}
	if got, verify := libraryRootStatus(filepath.Join(directory, "not-there"), root.identity); got != "unreachable" || verify {
		t.Fatal(got)
	}
	if got, verify := libraryRootStatus("navidrome:synthetic", ""); got != "remote" || verify {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(directory, "original.txt"), []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	libraryRootStatus(directory, root.identity)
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
	if value["root_status"] != "accessible" || value["root_verification_required"] != false || value["missing"] != float64(55) || len(value["items"].([]any)) != 50 {
		t.Fatalf("bad diagnostic: %v", value)
	}
	if impact := value["missing_impact"].(map[string]any); impact["status"] != "unavailable" || impact["reason"] != "scan_incomplete" {
		t.Fatalf("incomplete scan impact: %v", impact)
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

func TestLibraryMissingImpactPostgres(t *testing.T) {
	ctx, s, fixture := scanJobsPostgresFixture(t)
	s.upstream, s.proxy = nil, nil
	s.lifecycle = &standaloneLifecycle{ctx: ctx}
	root, directory := scanIntegrationRoot(t)
	library, alt := fixture.SecondLibraryID, fixture.LibraryID
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET root=$1,root_identity=$2,status='complete',last_scan='2026-01-02T00:00:00Z' WHERE id=$3`, directory, root.identity, library)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO libraries(id,status) VALUES('disconnected','unavailable'),('unscanned','not_scanned');
CREATE TABLE release_tracks(id varchar PRIMARY KEY, recording_id varchar NOT NULL);
CREATE TABLE file_assets(id varchar PRIMARY KEY,library_id varchar NOT NULL,status varchar NOT NULL,relative_path text NOT NULL DEFAULT 'synthetic.flac',tags jsonb NOT NULL DEFAULT '{}',size text NOT NULL DEFAULT '1',release_track_id varchar NOT NULL);
CREATE TABLE core_user_state(user_id varchar NOT NULL,recording_id varchar NOT NULL,"values" json NOT NULL,PRIMARY KEY(user_id,recording_id));
CREATE TABLE playlists(id varchar PRIMARY KEY,owner_id varchar NOT NULL,kind varchar NOT NULL,entries json NOT NULL,
 name varchar NOT NULL DEFAULT 'Synthetic',rule json,sort_by varchar NOT NULL DEFAULT 'title',"limit" int NOT NULL DEFAULT 100,version int NOT NULL DEFAULT 1);
INSERT INTO release_tracks VALUES('t1','r1'),('t1-alt','r1'),('t2','r2'),('t3','r3'),('t4','r4'),('t5','r5');
INSERT INTO core_user_state VALUES
 ('owner','r1','{"favorite":true,"legacy":"\u0000"}'),('owner','r2','{"favorite":true}'),('other','r3','{"favorite":true}'),
 ('owner','r4','{"favorite":"junk"}'),('owner','r5','["favorite"]');
INSERT INTO playlists(id,owner_id,kind,entries) VALUES
 ('p2','owner','static','["\u0000","gone1-copy","\ud800",null]'),
 ('p3','other','STATIC','["gone1"]'),
 ('p4','owner','SMART','["gone2"]'),
 ('p6','owner','STATIC','[{},42]'),
 ('p5','owner','static','{"malformed":"gone1"}');`)
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET status='complete' WHERE id=$1`, alt)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO file_assets(id,library_id,status,release_track_id) VALUES
 ('gone1',$1,'missing','t1'),('gone1-copy',$1,'missing','t1-alt'),('gone2',$1,'missing','t2'),('gone3',$1,'missing','t3'),
 ('gone4',$1,'missing','t4'),('gone5',$1,'missing','t5'),('42',$1,'missing','t5'),
 ('visible',$2,'available','t1-alt'),('foreign',$2,'missing','t2'),('unreachable','disconnected','available','t2'),
 ('unverified','unscanned','available','t2')`, library, alt)

	playlist := artistEditHTTP(t, s, "POST", "/api/playlists", "Bearer "+scanJobsRuntimeAdmin,
		map[string]any{"name": "Synthetic impact", "kind": "STATIC", "entries": []string{"gone1", "gone1", "gone2", "visible", "foreign"}}, 201)
	if playlist["kind"] != "STATIC" {
		t.Fatal("fixture was not created through the real static playlist contract")
	}

	snapshot := func() string {
		t.Helper()
		var result string
		if err := s.pool.QueryRow(ctx, `SELECT json_build_array(
         (SELECT json_agg(row_to_json(a) ORDER BY id) FROM file_assets a),
         (SELECT json_agg(row_to_json(p) ORDER BY id) FROM playlists p),
         (SELECT json_agg(row_to_json(c) ORDER BY user_id,recording_id) FROM core_user_state c))::text`).Scan(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := snapshot()
	read := func() libraryMissingImpact {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/libraries/"+library+"/diagnostics", nil)
		req.Header.Set("Authorization", "Bearer "+scanJobsRuntimeAdmin)
		writer := httptest.NewRecorder()
		s.ServeHTTP(writer, req)
		var body struct {
			Impact libraryMissingImpact `json:"missing_impact"`
		}
		if writer.Code != 200 || json.Unmarshal(writer.Body.Bytes(), &body) != nil {
			t.Fatalf("diagnostic response: %d %s", writer.Code, writer.Body.String())
		}
		return body.Impact
	}
	want := libraryMissingImpact{Basis: "last_scan", Status: "ready", FavoriteRecordings: 2, FavoriteRecordingsWithAvailableCopy: 1, PlaylistEntries: 4, Playlists: 2}
	if got := read(); got != want {
		t.Fatalf("wrong impact: got %+v want %+v", got, want)
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	got, err := readLibraryMissingImpact(ctx, tx, principal{User: "owner", Libraries: []string{library}}, library)
	if err != nil || got.FavoriteRecordingsWithAvailableCopy != 0 {
		t.Fatalf("unpermitted alternate reported: %+v %v", got, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO scan_jobs(id,library_id,status,created_at) VALUES('active',$1,'queued','synthetic')`, library)
	if got := read(); got != (libraryMissingImpact{Basis: "last_scan", Status: "unavailable", Reason: "scan_active"}) {
		t.Fatalf("active scan impact: %+v", got)
	}
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM scan_jobs WHERE id='active'`)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO scan_jobs(id,library_id,status,created_at,finished_at)
VALUES('prior',$1,'failed','2026-01-01T00:00:00Z','2026-01-01T01:00:00Z')`, library)
	if got := read(); got != want {
		t.Fatalf("older failed scan suppressed current complete result: %+v", got)
	}
	scanJobsSQL(t, ctx, s.pool, `UPDATE scan_jobs SET status='partial',finished_at='2026-01-03T00:00:00Z' WHERE id='prior'`)
	if got := read(); got != (libraryMissingImpact{Basis: "last_scan", Status: "unavailable", Reason: "scan_incomplete"}) {
		t.Fatalf("recent partial job impact: %+v", got)
	}
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM scan_jobs WHERE id='prior'`)
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET scan_report='{"errors":[{}]}' WHERE id=$1`, library)
	if got := read(); got != (libraryMissingImpact{Basis: "last_scan", Status: "unavailable", Reason: "scan_incomplete"}) {
		t.Fatalf("scan report with file errors impact: %+v", got)
	}
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET scan_report='{}' WHERE id=$1`, library)
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET status='partial' WHERE id=$1`, library)
	if got := read(); got != (libraryMissingImpact{Basis: "last_scan", Status: "unavailable", Reason: "scan_incomplete"}) {
		t.Fatalf("partial scan impact: %+v", got)
	}
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET status='complete',root_identity='another-mount' WHERE id=$1`, library)
	if got := read(); got != (libraryMissingImpact{Basis: "last_scan", Status: "unavailable", Reason: "root_unverified"}) {
		t.Fatalf("unverified root impact: %+v", got)
	}
	if snapshot() != before {
		t.Fatal("diagnostics updated catalog, favorites, or playlists")
	}
}
