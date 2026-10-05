package main

import (
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

//go:embed user_data_input_fixture.json
var userDataInputs []byte

func TestUserDataPythonInputs(t *testing.T) {
	var cases []struct {
		Kind       string
		Input      json.RawMessage
		Valid      bool
		Normalized map[string]any
		Texts      map[string][]string
	}
	if err := json.Unmarshal(userDataInputs, &cases); err != nil {
		t.Fatal(err)
	}
	for i, item := range cases {
		if item.Kind == "tags" {
			input, err := parseTagsInput(item.Input)
			if (err == nil) != item.Valid {
				t.Fatalf("tags fixture %d: %v", i, err)
			}
			if err == nil {
				texts := map[string][]string{}
				for key, values := range input.Values {
					if len(values) == 0 {
						continue
					}
					for _, text := range values {
						texts[key] = append(texts[key], normalized(text))
					}
				}
				if !reflect.DeepEqual(texts, item.Texts) {
					t.Fatalf("normalized fixture %d differs", i)
				}
			}
		} else {
			input, err := parseHistoryInput(item.Input, item.Kind == "offline", time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC))
			if (err == nil) != item.Valid {
				t.Fatalf("history fixture %d: %v", i, err)
			}
			if err == nil && (input.Stamp != item.Normalized["played_at"] || input.Event != item.Normalized["event_id"] || input.Seconds != item.Normalized["listened_seconds"]) {
				t.Fatalf("history fixture %d normalized values differ", i)
			}
		}
	}
}

func TestUserDataCompatibilityPreservesBodyAndCredentials(t *testing.T) {
	for _, test := range []struct{ path, method, body, kind string }{
		{"/api/history", "POST", `{"event_id":"bad"}`, "application/json"},
		{"/api/offline/history", "POST", `{`, "application/json"},
		{"/api/assets/test/user-tags", "PUT", `{"values":{}}`, "application/json"},
		{"/api/assets/test/user-tags", "PUT", `{"values":{},"expected_version":0}`, "text/plain"},
		{"/api/history", "POST", `{"source":"` + strings.Repeat("x", 1<<20) + `"}`, "application/json"},
	} {
		backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != test.body || r.Method != test.method || r.Header.Get("Authorization") != "Bearer reader" || r.Header.Get("Tailscale-User-Login") != "" {
				t.Error("compatibility body or identity changed")
			}
			w.WriteHeader(422)
		}))
		u, _ := url.Parse(backend.URL)
		s := newServer(nil, "test", u)
		r := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
		r.Header.Set("Content-Type", test.kind)
		r.Header.Set("Authorization", "Bearer reader")
		r.Header.Set("Tailscale-User-Login", "owner")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		backend.Close()
		if w.Code != 422 {
			t.Fatal("compatibility route did not run")
		}
	}
}
