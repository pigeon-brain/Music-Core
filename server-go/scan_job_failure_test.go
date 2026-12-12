package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestScanProviderFailureClassification(t *testing.T) {
	const private = "synthetic-provider-private-response"
	for _, tc := range []struct {
		name   string
		status int
		body   string
		err    error
		code   scanFailureCode
	}{
		{"http authentication", 401, private, nil, scanAuthentication},
		{"http permission", 403, private, nil, scanPermission},
		{"http timeout", 504, private, nil, scanTimeout},
		{"http availability", 503, private, nil, scanConnection},
		{"socket timeout", 0, "", &net.DNSError{Err: private, IsTimeout: true}, scanTimeout},
		{"socket connection", 0, "", &net.DNSError{Err: private}, scanConnection},
		{"bad json", 200, private, nil, scanInvalidFormat},
		{"protocol authentication", 200, `{"subsonic-response":{"status":"failed","error":{"code":40,"message":"` + private + `"}}}`, nil, scanAuthentication},
		{"protocol permission", 200, `{"subsonic-response":{"status":"failed","error":{"code":50,"message":"` + private + `"}}}`, nil, scanPermission},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := newRemoteSourcesRuntime()
			t.Cleanup(runtime.close)
			runtime.client.Transport = sourceRegistryRoundTrip(func(*http.Request) (*http.Response, error) {
				if tc.err != nil {
					return nil, tc.err
				}
				return &http.Response{StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			_, err := sourceRegistryRead(context.Background(), runtime, "https://source.invalid", "synthetic", "synthetic", "search3", url.Values{}, 0)
			if err == nil || scanFailureCodeOf(err) != tc.code || strings.Contains(err.Error(), private) {
				t.Fatalf("failure must be classified and sanitized: code=%s", scanFailureCodeOf(err))
			}
			if scanPublicHTTPFailure(err) == nil {
				t.Fatal("existing safe provider HTTP error disappeared")
			}
		})
	}
}

type scanFailureBody struct{ err error }

func (body scanFailureBody) Read([]byte) (int, error) { return 0, body.err }
func (scanFailureBody) Close() error                  { return nil }

func TestScanProviderReadAndBudgetFailureClassification(t *testing.T) {
	const private = "synthetic-private-read-error"
	for _, tc := range []struct {
		name, encoding string
		err            error
		code           scanFailureCode
	}{
		{"body reset", "", &net.OpError{Op: "read", Err: syscall.ECONNRESET}, scanConnection},
		{"compressed header reset", "gzip", syscall.ECONNRESET, scanConnection},
		{"body read timeout", "", &net.DNSError{Err: private, IsTimeout: true}, scanTimeout},
		{"unexplained truncated body", "", io.ErrUnexpectedEOF, scanInvalidFormat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := newRemoteSourcesRuntime()
			t.Cleanup(runtime.close)
			runtime.client.Transport = sourceRegistryRoundTrip(func(*http.Request) (*http.Response, error) {
				header := make(http.Header)
				header.Set("Content-Encoding", tc.encoding)
				return &http.Response{StatusCode: 200, Header: header, Body: scanFailureBody{tc.err}}, nil
			})
			_, err := sourceRegistryRead(context.Background(), runtime, "https://source.invalid", "synthetic", "synthetic", "search3", nil, 0)
			if err == nil || scanFailureCodeOf(err) != tc.code || scanPublicHTTPFailure(err) == nil || strings.Contains(err.Error(), private) {
				t.Fatalf("unexpected bounded read failure: code=%s", scanFailureCodeOf(err))
			}
		})
	}
	t.Run("own request budget", func(t *testing.T) {
		runtime := newRemoteSourcesRuntime()
		t.Cleanup(runtime.close)
		runtime.client.Transport = sourceRegistryRoundTrip(func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		})
		_, err := sourceRegistryRead(context.Background(), runtime, "https://source.invalid", "synthetic", "synthetic", "search3", nil, 10*time.Millisecond)
		if err == nil || scanFailureCodeOf(err) != scanTimeout || scanPublicHTTPFailure(err) == nil {
			t.Fatalf("bounded request lost its typed and legacy failure: code=%s", scanFailureCodeOf(err))
		}
	})
}

func TestScanFailureSurvivesProgressReplacementPostgres(t *testing.T) {
	ctx, s, f := scanJobsPostgresFixture(t)
	owner := scanJobsOwner(t, ctx, s, 0, false)
	queued, err := owner.submit(ctx, "", f.LibraryID, false)
	if err != nil {
		t.Fatal(err)
	}
	running, err := owner.claim()
	if err != nil || running.ID != queued.ID {
		t.Fatalf("failed to claim synthetic scan: %T", err)
	}
	if err = owner.progress(ctx, running.ID, map[string]any{"stage": "reading", "files_seen": 1}); err != nil {
		t.Fatal(err)
	}
	if err = owner.progress(ctx, running.ID, map[string]any{"stage": "indexing", "files_seen": 2}); err != nil {
		t.Fatal(err)
	}
	const private = "synthetic-raw-source-message"
	owner.finish(running, nil, scanCategorize(scanPermission, &scanFailure{"ValueError", private}))
	if err = owner.progress(ctx, running.ID, map[string]any{"stage": "late"}); err == nil {
		t.Fatal("late progress overwrote terminal job")
	}
	route := "/api/scans/" + running.ID
	result := artistEditHTTP(t, s, http.MethodGet, route, "Bearer "+scanJobsRuntimeAdmin, nil, 200)
	progress, ok := result["progress"].(map[string]any)
	if !ok || progress["stage"] != "indexing" || progress["files_seen"] != json.Number("2") {
		t.Fatal("last public progress was lost")
	}
	failure, ok := result["failure"].(map[string]any)
	if !ok || failure["code"] != string(scanPermission) || result["status"] != "failed" {
		t.Fatal("typed terminal failure was lost")
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), private) || strings.Contains(string(raw), scanJobFailureKey) {
		t.Fatal("private failure data leaked")
	}
}
