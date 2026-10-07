package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

//go:embed native_validation_fixture.json
var nativeValidationFixtureJSON []byte

//go:embed native_rule_validation_fixture.json
var nativeRuleValidationFixtureJSON []byte

//go:embed native_library_validation_fixture.json
var nativeLibraryValidationFixtureJSON []byte

func TestNativeRuleValidationOriginalHTTPPostgres(t *testing.T) {
	runNativeDocumentValidationFixture(t, nativeRuleValidationFixtureJSON, []string{"filter_presets", "filter_preset_receipts", "mix_recipes"})
}

func TestNativeLibraryValidationOriginalHTTPPostgres(t *testing.T) {
	runNativeDocumentValidationFixture(t, nativeLibraryValidationFixtureJSON, []string{"provider_mappings", "playlists", "playlist_receipts", "state_imports", "state_import_receipts"})
}

func TestImportPreviewAuthBeforeDocumentDecodePostgres(t *testing.T) {
	ctx, s, _ := sourcePlaylistPostgresFixture(t)
	// The import envelope legitimately exceeds the ordinary API's 1 MiB cap.
	// An invalid token must fail before decoding this document; an invalid model
	// with the same size still follows auth and the preview-specific 24 MiB cap.
	content := strings.Repeat("A", (1<<20)+4)
	for _, c := range []struct {
		raw, token string
		status     int
	}{
		{`{"library_id":"` + sourcePlaylistTestLibrary + `","content_base64":"` + content + `"}`, "invalid", 401},
		{`{"unknown":"` + content + `"}`, "invalid", 401},
		{`{"unknown":"` + content + `"}`, "synthetic-source-playlist-admin-token", 422},
	} {
		r := httptest.NewRequest("POST", "/api/imports/musicbee/preview", strings.NewReader(c.raw)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+c.token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != c.status || w.Body.Len() > 200 {
			t.Fatalf("large preview auth/model contract: %d != %d", w.Code, c.status)
		}
	}
	var count int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM state_imports`).Scan(&count); err != nil || count != 0 {
		t.Fatal("rejected preview persisted state", count, err)
	}
}

func runNativeDocumentValidationFixture(t *testing.T, fixture []byte, tables []string) {
	t.Helper()
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"reader", "revoked"} {
		digest := sha256.Sum256([]byte("synthetic-validation-" + user))
		if _, err := pool.Exec(ctx, `INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked) VALUES($1,$1,$2,'[]',$3)`, user, hex.EncodeToString(digest[:]), user == "revoked"); err != nil {
			t.Fatal(err)
		}
	}
	s := newServer(pool, "synthetic-validation-owner", nil)
	var cases []struct {
		Method, Path, Raw, Actor string
		Status                   int
	}
	if err := json.Unmarshal(fixture, &cases); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		r := httptest.NewRequest(c.Method, c.Path, strings.NewReader(c.Raw)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		if c.Actor != "absent" {
			r.Header.Set("Authorization", "Bearer synthetic-validation-"+c.Actor)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != c.Status || w.Header().Get("Cache-Control") != "no-store" || c.Status == 405 && w.Header().Get("Allow") == "" {
			t.Fatalf("case %d %s %s actor=%s: got %d want %d", i, c.Method, c.Path, c.Actor, w.Code, c.Status)
		}
		if strings.Contains(w.Body.String(), "synthetic-validation-") || strings.Contains(w.Body.String(), `"input"`) {
			t.Fatal("validation response echoed private request input")
		}
	}
	for _, table := range tables {
		var count int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("unexpected %s write: count=%d err=%v", table, count, err)
		}
	}
	t.Logf("original document HTTP cases=%d", len(cases))
}

func TestNativeValidationOriginalHTTPPostgres(t *testing.T) {
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"reader", "revoked"} {
		digest := sha256.Sum256([]byte("synthetic-validation-" + user))
		if _, err := pool.Exec(ctx, `INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked) VALUES($1,$1,$2,'[]',$3)`, user, hex.EncodeToString(digest[:]), user == "revoked"); err != nil {
			t.Fatal(err)
		}
	}
	s := newServer(pool, "synthetic-validation-owner", nil)
	var cases []struct {
		Method, Path, Raw, Actor, Content, Allow string
		Status                                   int
	}
	if err := json.Unmarshal(nativeValidationFixtureJSON, &cases); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		r := httptest.NewRequest(c.Method, c.Path, strings.NewReader(c.Raw)).WithContext(ctx)
		r.Header.Set("Content-Type", c.Content)
		if c.Actor != "absent" {
			r.Header.Set("Authorization", "Bearer synthetic-validation-"+c.Actor)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != c.Status {
			t.Fatalf("case %d %s %s actor=%s: got %d want %d: %s", i, c.Method, c.Path, c.Actor, w.Code, c.Status, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("case %d private error cacheable", i)
		}
		if c.Status == 405 && w.Header().Get("Allow") == "" {
			t.Fatalf("case %d missing Allow", i)
		}
		if strings.Contains(w.Body.String(), "synthetic-validation-") || strings.Contains(w.Body.String(), "Bearer") || strings.Contains(w.Body.String(), `"input"`) {
			t.Fatalf("case %d request content exposed", i)
		}
	}
	// New native errors must never persist a partially validated request.
	for _, table := range []string{"playlists", "user_tags", "core_user_state", "preference_receipts", "listen_events"} {
		var count int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("unexpected %s mutation count=%d err=%v", table, count, err)
		}
	}
}

func TestNativeValidationBodyBoundAndSyntax(t *testing.T) {
	s := newServer(nil, "synthetic", nil)
	r := httptest.NewRequest("POST", "/api/tokens", strings.NewReader(strings.Repeat("x", (1<<20)+1)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 413 || w.Body.Len() > 200 {
		t.Fatal("oversized body was not bounded", w.Code)
	}
	for _, c := range []struct {
		raw   string
		valid bool
	}{
		{`[NaN,Infinity,-Infinity]`, true}, {`{"x":"NaN \\\" Infinity"}`, true},
		{`[1NaN]`, false}, {`[NaNx]`, false}, {`[NaNNaN]`, false}, {` `, false}, {`{`, false},
	} {
		if coreJSONSyntaxValid([]byte(c.raw)) != c.valid {
			t.Fatalf("syntax mismatch %s", c.raw)
		}
	}
}
