package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSynchronousScanDurableOwnerPostgres(t *testing.T) {
	ctx, s, fixture := scanJobsPostgresFixture(t)
	s.upstream, s.proxy = nil, nil
	owner := scanJobsOwner(t, ctx, s, 0, false)
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	report := map[string]any{"status": "partial", "added": 2, "errors": []any{}, "updated": 0}
	owner.execute = func(ctx context.Context, library, job string, progress func(map[string]any) error) (map[string]any, error) {
		calls.Add(1)
		close(entered)
		select {
		case <-release:
			return report, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	owner.start()
	job, err := owner.submit(ctx, "Bearer "+scanJobsRuntimeAdmin, fixture.LibraryID, true)
	if err != nil {
		t.Fatal(err)
	}
	scanJobsWait(t, entered)
	// Canceling a synchronous waiter leaves the durable, already running job.
	waitCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		_, err := s.synchronousScan(waitCtx, "Bearer "+scanJobsRuntimeAdmin, fixture.LibraryID)
		done <- err
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled waiter: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled waiter blocked")
	}
	if row := scanJobsReadRow(t, ctx, s, job.ID); row.Status != "running" {
		t.Fatal("waiter canceled owner")
	}
	for _, c := range []struct {
		token, library string
		status         int
	}{
		{"Bearer synthetic-invalid", fixture.LibraryID, 401},
		{"Bearer " + scanJobsRuntimeReader, fixture.LibraryID, 403},
		{"Bearer " + scanJobsRuntimeAdmin, "synthetic-missing", 404},
	} {
		r := httptest.NewRequest("POST", "/api/libraries/"+c.library+"/scan", nil)
		r.Header.Set("Authorization", c.token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != c.status {
			t.Fatalf("scan boundary %d != %d", w.Code, c.status)
		}
	}
	// Observe the blocking handler while its owner is waiting on synthetic I/O.
	response := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/libraries/"+fixture.LibraryID+"/scan", nil)
	r.Header.Set("Authorization", "Bearer "+scanJobsRuntimeAdmin)
	leases := make(chan int32, 1)
	go func() {
		time.Sleep(100 * time.Millisecond)
		leases <- s.pool.Stat().AcquiredConns()
		close(release)
	}()
	s.ServeHTTP(response, r)
	if acquired := <-leases; acquired != 0 {
		t.Fatalf("waiter held %d DB connections", acquired)
	}
	if calls.Load() != 1 || response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("sync route did not join the single owner")
	}
	var actual map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &actual); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(report)
	var expected map[string]any
	_ = json.Unmarshal(encoded, &expected)
	if !reflect.DeepEqual(actual, expected) {
		t.Fatal("sync route returned an envelope instead of the actual report")
	}
	if row := scanJobsReadRow(t, ctx, s, job.ID); row.Status != "partial" {
		t.Fatal("report not durable")
	}
}

func TestSynchronousScanPublicHTTPFailurePostgres(t *testing.T) {
	for _, cause := range []error{
		&coreHTTPError{409, "저장소 설정이 변경됐습니다. 목록을 다시 갱신하세요."},
		mediaError(503, "음악 저장소 연결 정보를 읽지 못했습니다."),
	} {
		t.Run(fmt.Sprint(scanPublicHTTPFailure(cause).Status), func(t *testing.T) {
			ctx, s, f := scanJobsPostgresFixture(t)
			s.upstream, s.proxy = nil, nil
			owner := scanJobsOwner(t, ctx, s, 0, false)
			owner.execute = func(_ context.Context, _, _ string, progress func(map[string]any) error) (map[string]any, error) {
				if err := progress(map[string]any{"added": 2}); err != nil {
					return nil, err
				}
				return nil, fmt.Errorf("private wrapper must not escape: %w", cause)
			}
			owner.start()
			r := httptest.NewRequest("POST", "/api/libraries/"+f.LibraryID+"/scan", nil)
			r.Header.Set("Authorization", "Bearer "+scanJobsRuntimeAdmin)
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			want := scanPublicHTTPFailure(cause)
			var response map[string]string
			if w.Code != want.Status || json.Unmarshal(w.Body.Bytes(), &response) != nil || response["detail"] != want.Message {
				t.Fatalf("HTTP cause lost: status=%d body=%s", w.Code, w.Body.String())
			}
			// Read through both public routes and SQL after the owner closes:
			// preservation must not depend on a process-local completion cache.
			owner.close()
			var id string
			var durable json.RawMessage
			if err := s.pool.QueryRow(ctx, `SELECT id,progress FROM scan_jobs WHERE library_id=$1`, f.LibraryID).Scan(&id, &durable); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(durable), scanHTTPFailureKey) || strings.Contains(string(durable), "private") {
				t.Fatal("public failure not durable or private wrapper persisted")
			}
			for _, path := range []string{"/api/scans", "/api/scans/" + id} {
				r := httptest.NewRequest("GET", path, nil)
				r.Header.Set("Authorization", "Bearer "+scanJobsRuntimeAdmin)
				w := httptest.NewRecorder()
				s.ServeHTTP(w, r)
				if w.Code != 200 || strings.Contains(w.Body.String(), scanHTTPFailureKey) || strings.Contains(w.Body.String(), want.Message) || !strings.Contains(w.Body.String(), `"added":2`) || !strings.Contains(w.Body.String(), "HTTPException") {
					t.Fatal("async progress/error contract changed", w.Code, w.Body.String())
				}
			}
		})
	}
}

func TestSynchronousScanFailurePostgres(t *testing.T) {
	for _, kind := range []string{"ValueError", "RuntimeError", "unavailable"} {
		t.Run(kind, func(t *testing.T) {
			ctx, s, f := scanJobsPostgresFixture(t)
			owner := scanJobsOwner(t, ctx, s, 0, false)
			owner.execute = func(context.Context, string, string, func(map[string]any) error) (map[string]any, error) {
				if kind == "unavailable" {
					return map[string]any{"status": "unavailable", "added": 0}, nil
				}
				return nil, &scanFailure{kind, "private synthetic path must not escape"}
			}
			auth := "Bearer " + scanJobsRuntimeAdmin
			owner.start()
			result, err := s.synchronousScan(ctx, auth, f.LibraryID)
			if kind == "unavailable" {
				var report map[string]any
				if err != nil || json.Unmarshal(result, &report) != nil || report["status"] != "unavailable" {
					t.Fatal("unavailable report lost")
				}
				return
			}
			var failure *coreHTTPError
			want := 500
			if kind == "ValueError" {
				want = 400
			}
			if !errors.As(err, &failure) || failure.Status != want || strings.Contains(failure.Message, "private") {
				t.Fatal("failure contract leaked or changed status")
			}
		})
	}
}
