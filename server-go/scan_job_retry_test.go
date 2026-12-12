package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestScanJobsPostgresManualRetryHistoryAndFence(t *testing.T) {
	ctx, s, fixture := scanJobsPostgresFixture(t)
	admin := "Bearer " + scanJobsRuntimeAdmin
	owner := scanJobsOwner(t, ctx, s, 0, false)
	library := fixture.LibraryID

	submit := func() scanJobData {
		job, err := owner.submit(ctx, admin, library, true)
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	fail := func(job scanJobData) {
		t.Helper()
		scanJobsSQL(t, ctx, s.pool, `UPDATE scan_jobs SET status='failed',finished_at='2026-01-01T00:00:00Z',
progress='{"files_seen":3,"__musiccore_scan_failure_v1":{"code":"authentication"}}',error='Synthetic scan failure' WHERE id=$1`, job.ID)
	}
	original := submit()
	fail(original)
	path := "/api/scans/" + original.ID
	before := scanJobsReadRow(t, ctx, s, original.ID)
	artistEditHTTP(t, s, "POST", path+"/retry", "Bearer "+scanJobsRuntimeReader, map[string]any{}, 403)
	artistEditHTTP(t, s, "POST", path+"/retry", admin, map[string]any{"folder_path": "alternate"}, 422)
	artistEditHTTP(t, s, "POST", "/api/scans/missing/retry", admin, map[string]any{}, 404)
	result := artistEditHTTP(t, s, "GET", path, admin, nil, 200)
	if result["retry"].(map[string]any)["eligible"] != true {
		t.Fatal("manual retry should allow an authentication failure on the same source")
	}

	active := submit()
	artistEditHTTP(t, s, "POST", path+"/retry", admin, map[string]any{}, 409)
	fail(active)
	var group sync.WaitGroup
	ids := make(chan string, 8)
	for range cap(ids) {
		group.Add(1)
		go func() {
			defer group.Done()
			req := httptest.NewRequest("POST", path+"/retry", nil).WithContext(ctx)
			req.Header.Set("Authorization", admin)
			response := httptest.NewRecorder()
			s.ServeHTTP(response, req)
			var job scanJobData
			if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &job) != nil || job.RetryOf == nil || *job.RetryOf != original.ID {
				t.Errorf("concurrent retry status %d: %s", response.Code, response.Body.String())
				return
			}
			ids <- job.ID
		}()
	}
	group.Wait()
	close(ids)
	var childID string
	for id := range ids {
		if childID != "" && childID != id {
			t.Fatal("retry created two different children")
		}
		childID = id
	}
	if childID == "" {
		t.Fatal("retry returned no child")
	}
	result = artistEditHTTP(t, s, "GET", path, admin, nil, 200)
	if result["retry_job_id"] != childID || result["retry"].(map[string]any)["reason"] != "already_retried" {
		t.Fatal("parent API did not report the linked job")
	}
	if !reflect.DeepEqual(before, scanJobsReadRow(t, ctx, s, original.ID)) {
		t.Fatal("original durable job changed")
	}

	owner.close()
	owner = scanJobsOwner(t, ctx, s, 0, false)
	child := artistEditHTTP(t, s, "POST", path+"/retry", admin, map[string]any{}, 202)
	if child["id"] != childID || child["status"] != "interrupted" {
		t.Fatal("retry lineage did not survive restart")
	}
	childPath := "/api/scans/" + childID
	second := artistEditHTTP(t, s, "POST", childPath+"/retry", admin, map[string]any{}, 202)
	secondID := second["id"].(string)
	scanJobsSQL(t, ctx, s.pool, `UPDATE remote_sources SET generation=generation+1 WHERE library_id=$1`, library)
	owner.execute = func(context.Context, string, string, func(map[string]any) error) (map[string]any, error) {
		t.Error("worker called remote provider after the original source changed")
		return nil, nil
	}
	owner.start()
	scanJobsWaitTerminal(t, ctx, s, secondID)
	changed := artistEditHTTP(t, s, "GET", "/api/scans/"+secondID, admin, nil, 200)
	if changed["failure"].(map[string]any)["code"] != "source_changed" || changed["retry"].(map[string]any)["reason"] != "source_changed" {
		t.Fatal("worker or API failed to fence a changed source")
	}
	artistEditHTTP(t, s, "POST", "/api/scans/"+secondID+"/retry", admin, map[string]any{}, 409)

	scanJobsSQL(t, ctx, s.pool, `INSERT INTO scan_jobs(id,library_id,status,created_at,progress) VALUES('legacy', $1,'failed','2026-01-01T00:00:00Z','{"folder_path":"unproven"}')`, library)
	legacy := artistEditHTTP(t, s, "GET", "/api/scans/legacy", admin, nil, 200)
	if legacy["retry"].(map[string]any)["reason"] != "legacy_scope_unknown" || legacy["operation"] != nil {
		t.Fatal("legacy progress was treated as durable scope")
	}
	artistEditHTTP(t, s, "POST", "/api/scans/legacy/retry", admin, map[string]any{}, 409)
	for _, invalid := range []string{"null", "[]", "{} {}", strings.Repeat(" ", 1+16<<10)} {
		req := httptest.NewRequest("POST", path+"/retry", strings.NewReader(invalid))
		req.Header.Set("Authorization", admin)
		response := httptest.NewRecorder()
		s.ServeHTTP(response, req)
		if response.Code != 422 {
			t.Fatalf("invalid retry payload returned %d", response.Code)
		}
	}
}
