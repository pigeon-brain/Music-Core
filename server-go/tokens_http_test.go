package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestTokenFallbackPreservesRequestAndStripsIdentity(t *testing.T) {
	for _, test := range []struct{ method, path, body, content string }{
		{"POST", "/api/tokens", `{"user_id":"valid"}`, "application/json"},
		{"POST", "/api/tokens", `{"user_id":"valid","library_ids":[],"unexpected":true}`, "application/json"},
		{"POST", "/api/tokens", `{"user_id":"valid","library_ids":[]}`, "text/plain"},
		{"POST", "/api/tokens", `{"user_id":"` + strings.Repeat("x", 1<<20) + `","library_ids":[]}`, "application/json"},
		{"GET", "/api/tokens?offset=7", "", ""},
		{"PATCH", "/api/tokens/arbitrary", `{"revoked":false}`, "application/json"},
	} {
		t.Run(test.method+test.path, func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != test.body || r.Method != test.method || r.URL.RequestURI() != test.path {
					t.Error("original token request changed")
				}
				if r.Header.Get("Authorization") != "Bearer synthetic-reader" || r.Header.Get("Tailscale-User-Login") != "" || r.Header.Get("Content-Type") != test.content {
					t.Error("credential/content type changed or untrusted identity survived")
				}
				w.WriteHeader(422)
			}))
			defer backend.Close()
			upstream, _ := url.Parse(backend.URL)
			app := newServer(nil, "synthetic-test", upstream)
			request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			request.Header.Set("Authorization", "Bearer synthetic-reader")
			request.Header.Set("Tailscale-User-Login", "owner")
			request.Header.Set("Content-Type", test.content)
			response := httptest.NewRecorder()
			app.ServeHTTP(response, request)
			if response.Code != 422 {
				t.Fatal("request did not reach original validator", response.Code)
			}
		})
	}
}
