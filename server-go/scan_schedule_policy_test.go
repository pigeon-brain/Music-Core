package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

func TestScanJobsPostgresAutomaticBudgetSurvivesRestart(t *testing.T) {
	ctx, s, fixture := scanJobsPostgresFixture(t)
	library := fixture.LibraryID
	admin := "Bearer " + scanJobsRuntimeAdmin
	base := time.Now().UTC().Add(-24 * time.Hour)
	owner := scanJobsOwner(t, ctx, s, 300*time.Second, true)
	s.lifecycle = &standaloneLifecycle{}
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET last_scan=$2 WHERE id=$1`, library, playbackStamp(base.Add(-time.Hour)))
	read := func(expectedStatus, reason string, count float64) {
		t.Helper()
		request := httptest.NewRequest("GET", "/api/libraries", nil).WithContext(ctx)
		request.Header.Set("Authorization", admin)
		response := httptest.NewRecorder()
		s.ServeHTTP(response, request)
		var rows []struct {
			ID   string         `json:"id"`
			Auto map[string]any `json:"auto_scan"`
		}
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &rows) != nil {
			t.Fatalf("library response %d: %s", response.Code, response.Body)
		}
		for _, row := range rows {
			if row.ID == library && row.Auto["status"] == expectedStatus && row.Auto["consecutive_failures"] == count &&
				row.Auto["failure_limit"] == float64(3) && (reason == "" && row.Auto["reason"] == nil || row.Auto["reason"] == reason) {
				return
			}
		}
		t.Fatalf("library automatic policy mismatch: %#v", rows)
	}
	fail := func(id string, stamp time.Time, code scanFailureCode) {
		t.Helper()
		progress, _ := json.Marshal(map[string]any{scanJobFailureKey: scanJobFailure{Code: code}})
		scanJobsSQL(t, ctx, s.pool, `UPDATE scan_jobs SET status='failed',finished_at=$2,progress=$3 WHERE id=$1`, id, playbackStamp(stamp), progress)
	}
	mustDue := func(stamp time.Time, initiator string, want int) []scanJobData {
		t.Helper()
		jobs, err := owner.enqueueAutomatic(ctx, stamp, initiator)
		if err != nil || len(jobs) != want {
			t.Fatalf("at %s automated %s submit count %d, expected %d (%v)", stamp, initiator, len(jobs), want, err)
		}
		return jobs
	}
	for i := range 3 {
		stamp := base.Add(time.Duration(i) * 5 * time.Minute)
		job := mustDue(stamp, scanScheduled, 1)[0]
		fail(job.ID, stamp, scanTimeout)
		if i == 1 {
			scanJobsSQL(t, ctx, s.pool, `UPDATE scan_job_requests SET initiator=NULL WHERE job_id=$1`, job.ID)
		}
		mustDue(stamp.Add(time.Second), scanStartup, 0)
		mustDue(stamp.Add(4*time.Minute), scanScheduled, 0)
	}
	read("paused", "failure_limit", 3)
	owner.close()
	owner = scanJobsOwner(t, ctx, s, 300*time.Second, true)
	mustDue(base.Add(24*time.Hour), scanStartup, 0)
	mustDue(base.Add(24*time.Hour), scanScheduled, 0)
	read("paused", "failure_limit", 3)

	// An unrecoverable scoped operation cannot erase or increase the budget.
	scope, err := readScanSourceScope(ctx, s.pool, library)
	if err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO scan_jobs(id,library_id,status,created_at,progress) VALUES('folder-history',$1,'failed',$2,'{}')`, library, playbackStamp(base.Add(time.Hour)))
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO scan_job_requests(job_id,operation,source_fingerprint,initiator) VALUES('folder-history','{"folder_path":"Target"}',$1,'manual')`, scope.fingerprint)
	read("paused", "failure_limit", 3)

	manual, err := owner.submit(ctx, admin, library, true)
	if err != nil {
		t.Fatal("pause blocked explicit user request", err)
	}
	read("active", "", 0)
	fail(manual.ID, base.Add(2*time.Hour), scanAuthentication)
	read("paused", "authentication", 1)
	mustDue(base.Add(3*time.Hour), scanScheduled, 0)
	scanJobsSQL(t, ctx, s.pool, `UPDATE remote_sources SET generation=generation+1 WHERE library_id=$1`, library)
	job := mustDue(base.Add(4*time.Hour), scanScheduled, 1)[0]
	fail(job.ID, time.Now().UTC(), scanConnection)
	read("waiting", "", 1)
}
