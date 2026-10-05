package main

import (
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

//go:embed mix_recipes_input_fixture.json
var mixRecipeInputs []byte

func TestMixRecipePythonInputs(t *testing.T) {
	var cases []struct {
		Name       string
		Input      json.RawMessage
		Valid      bool
		Normalized json.RawMessage
	}
	if err := json.Unmarshal(mixRecipeInputs, &cases); err != nil {
		t.Fatal(err)
	}
	for _, item := range cases {
		t.Run(item.Name, func(t *testing.T) {
			input, err := parseMixRecipeInput(item.Input)
			if (err == nil) != item.Valid {
				t.Fatalf("Python validity %v differs: %v", item.Valid, err)
			}
			if err != nil {
				return
			}
			actual := map[string]any{"name": input.Name, "recipe": input.Recipe, "expected_version": json.Number(input.Version.String())}
			var expected any
			if err = tracksDecode(item.Normalized, &expected); err != nil {
				t.Fatal(err)
			}
			if !mixRecipeJSONEqual(actual, expected) {
				raw, _ := json.Marshal(actual)
				t.Fatalf("Python normalized document differs\nactual: %s\nexpected: %s", raw, item.Normalized)
			}
		})
	}
}

func TestMixRecipeCreationEquality(t *testing.T) {
	for _, item := range []struct {
		left, right string
		equal       bool
	}{
		{`{"value":1}`, `{"value":1.0}`, true},
		{`{"value":true}`, `{"value":1}`, true},
		{`{"value":false}`, `{"value":-0.0}`, true},
		{`{"value":[1,true,null]}`, `{"value":[1.0,1,null]}`, true},
		{`{"value":9007199254740993}`, `{"value":9007199254740993.0}`, false},
		{`{"value":0.1}`, `{"value":1e-1}`, true},
		{`{"value":"1"}`, `{"value":1}`, false},
		{`{"value":null}`, `{}`, false},
		{`{"value":[]}`, `{"value":null}`, false},
		{`{"value":[1,2]}`, `{"value":[2,1]}`, false},
		{`{"value":{}}`, `{"value":[]}`, false},
	} {
		var left, right any
		if err := tracksDecode([]byte(item.left), &left); err != nil {
			t.Fatal(err)
		}
		if err := tracksDecode([]byte(item.right), &right); err != nil {
			t.Fatal(err)
		}
		if mixRecipeJSONEqual(left, right) != item.equal {
			t.Fatalf("creation equality differs for %s and %s", item.left, item.right)
		}
	}
}

func TestMixRecipeCompatibilityPreservesBodyAndIdentity(t *testing.T) {
	const id = "12345678-1234-5678-abcd-1234567890ab"
	for _, item := range []struct{ method, path, body, content string }{
		{"PUT", "/api/mix/recipes/" + id, `{"name":"x","expected_version":0}`, "application/json"},
		{"PUT", "/api/mix/recipes/" + id, `{`, "application/json"},
		{"PUT", "/api/mix/recipes/" + id, `{"name":"x","expected_version":0,"recipe":{"sources":[{"name":"library"}]}}`, "text/plain"},
		{"PUT", "/api/mix/recipes/" + id, `{"name":"x","expected_version":0,"recipe":{"sources":[{"name":"library","extra":1}]}}`, "application/json"},
		{"PUT", "/api/mix/recipes/" + id, `{"name":"` + strings.Repeat("x", 1<<20) + `"}`, "application/json"},
		{"PUT", "/api/mix/recipes/bad", `{"name":"x"}`, "application/json"},
		{"DELETE", "/api/mix/recipes/" + id, "", ""},
		{"DELETE", "/api/mix/recipes/" + id + "?expected_version=0", "", ""},
		{"DELETE", "/api/mix/recipes/" + id + "?expected_version=1.5", "", ""},
		{"POST", "/api/mix/recipes", `{}`, "application/json"},
	} {
		t.Run(item.method+item.path+item.content, func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != item.body || r.Method != item.method || r.URL.RequestURI() != item.path || r.Header.Get("Authorization") != "Bearer reader" || r.Header.Get("Tailscale-User-Login") != "" {
					t.Error("compatibility body, URL or identity changed")
				}
				w.WriteHeader(422)
			}))
			defer backend.Close()
			u, _ := url.Parse(backend.URL)
			s := newServer(nil, "test", u)
			r := httptest.NewRequest(item.method, item.path, strings.NewReader(item.body))
			r.Header.Set("Content-Type", item.content)
			r.Header.Set("Authorization", "Bearer reader")
			r.Header.Set("Tailscale-User-Login", "owner")
			w := httptest.NewRecorder()
			if s.serveMixRecipes(w, r) {
				t.Fatal("invalid/unsupported request was consumed by the native route")
			}
			s.proxy.ServeHTTP(w, r)
			if w.Code != 422 {
				t.Fatal("compatibility route did not run")
			}
		})
	}
}
