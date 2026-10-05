package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestTracksLegacyValidationPreservesBodyAndIdentity(t *testing.T) {
	for _, test := range []struct{ body, kind string }{
		{`{"sort_by":"unsupported"}`, "application/json"},
		{`{"limit":0}`, "application/json"},
		{`{`, "application/json"},
		{`{"limit":100}`, "text/plain"},
		{`{"query":"` + strings.Repeat("x", 1<<20) + `"}`, "application/json"},
	} {
		t.Run(test.body[:min(len(test.body), 30)], func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != test.body {
					t.Error("legacy validator did not receive the original body")
				}
				if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer reader" || r.Header.Get("Tailscale-User-Login") != "" || r.Header.Get("Content-Type") != test.kind {
					t.Error("method, credentials or content type changed")
				}
				w.WriteHeader(422)
			}))
			defer backend.Close()
			u, _ := url.Parse(backend.URL)
			s := newServer(nil, "test", u)
			r := httptest.NewRequest(http.MethodPost, "/api/catalog/query", strings.NewReader(test.body))
			r.Header.Set("Authorization", "Bearer reader")
			r.Header.Set("Tailscale-User-Login", "owner")
			r.Header.Set("Content-Type", test.kind)
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if w.Code != 422 {
				t.Fatal("legacy validation did not run", w.Code)
			}
		})
	}
}
