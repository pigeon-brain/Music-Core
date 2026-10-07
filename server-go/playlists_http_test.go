package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestPlaylistFallbackPreservesBodyPathAndIdentity(t *testing.T) {
	for _, test := range []struct{ method, path, body, content string }{
		{"POST", "/api/playlists", `{"name":"Broken"}`, "application/json"},
		{"PUT", "/api/playlists/not-a-uuid", `{"name":"Broken","kind":"STATIC","unknown":true}`, "application/json"},
		{"PUT", "/api/playlists/arbitrary-id", `{"name":"Valid","kind":"STATIC","expected_version":9223372036854775808}`, "application/json"},
		{"DELETE", "/api/playlists/arbitrary-id?expected_version=9223372036854775808", "", ""},
		{"DELETE", "/api/playlists/arbitrary-id?expected_version=invalid", "", ""},
		{"POST", "/api/playlists", `{"name":"Valid","kind":"STATIC"}`, "text/plain"},
		{"POST", "/api/playlists", `{"name":"` + strings.Repeat("x", 1<<20) + `","kind":"STATIC"}`, "application/json"},
		{"POST", "/api/offline/playlists/a/commit", `{"operation_id":"original"}`, "application/json"},
		{"GET", "/api/offline/playlists/a/commit", `{"original":true}`, "application/json"},
		{"POST", "/api/provider-mappings", `{"original":true}`, "application/json"},
		{"POST", "/api/provider-mappings", `{"original":"` + strings.Repeat("x", 1<<20) + `"}`, "application/json"},
		{"GET", "/api/provider-mappings", `{"original":true}`, "application/json"},
		{"POST", "/api/assets/a/provenance", `{"original":true}`, "application/json"},
		{"POST", "/api/imports/musicbee/preview", `{"original":true}`, "application/json"},
		{"POST", "/api/imports/navidrome/preview", `{"original":true}`, "application/json"},
		{"POST", "/api/imports/not-a-uuid/apply", `{"original":true}`, "application/json"},
		{"GET", "/api/imports/not-a-uuid?offset=bad", "", ""},
		{"POST", "/api/import-options", `{"original":true}`, "application/json"},
		{"POST", "/api/playlists/a/export-m3u", `{"format":"original"}`, "application/json"},
	} {
		t.Run(test.method+test.path, func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != test.body || r.Method != test.method || r.URL.RequestURI() != test.path {
					t.Error("original playlist request changed")
				}
				if r.Header.Get("Authorization") != "Bearer synthetic-reader" || r.Header.Get("Tailscale-User-Login") != "" || r.Header.Get("Content-Type") != test.content {
					t.Error("identity/content type changed")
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
