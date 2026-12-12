package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestNormalizationAndScope(t *testing.T) {
	if normalized("Ａlbum Straße Σς") != "album strasse σσ" {
		t.Fatal("Unicode search contract")
	}
	if scopeID([]string{"b", "a", "a"}) != scopeID([]string{"a", "b"}) {
		t.Fatal("scope must be canonical")
	}
	if scopeID([]string{"a"}) == scopeID([]string{"a", "b"}) {
		t.Fatal("permission scopes collided")
	}
}

func TestQueryBoundary(t *testing.T) {
	for _, query := range []string{"limit=0", "limit=101", "offset=-1", "year=10000", "min_rating=NaN", "min_rating=0", "sort=title%3BDROP", "favorite=maybe", "artist_role=composer", "artist_id=aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa&artist_role=", "artist_id=aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa&artist_role=producer"} {
		v, _ := url.ParseQuery(query)
		if _, err := parseQuery(v); err == nil {
			t.Fatalf("accepted %s", query)
		}
	}
	v, _ := url.ParseQuery("favorite=no&descending=yes&limit=100&offset=999&min_rating=0.5")
	q, err := parseQuery(v)
	if err != nil || *q.Favorite || !*q.Descending || q.Limit != 100 {
		t.Fatal("valid query rejected")
	}
	if !strings.Contains(q.statement(), "rank_candidates AS MATERIALIZED") {
		t.Fatal("ranking requires live aggregates before pagination")
	}
	q, _ = parseQuery(url.Values{"sort": []string{"title"}})
	if !strings.Contains(q.statement(), "stats_targets AS (SELECT release_id FROM page)") {
		t.Fatal("ordinary pages aggregate only their own recordings")
	}
}

func TestProxyCannotGrantLoopbackOwner(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if values, ok := r.Header["X-Forwarded-Host"]; !ok || len(values) != 1 || values[0] != "" {
			t.Error("missing untrusted forward marker")
		}
		if r.Header.Get("Tailscale-User-Login") != "" || r.Header.Get("X-Forwarded-For") != "" {
			t.Error("spoofed identity forwarded")
		}
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("lost original token")
		}
		w.WriteHeader(204)
	}))
	defer backend.Close()
	u, _ := url.Parse(backend.URL)
	s := newServer(nil, "test", u)
	r := httptest.NewRequest("GET", "http://localhost/api/status", nil)
	r.Header.Set("Authorization", "Bearer test")
	r.Header.Set("X-Forwarded-For", "100.64.0.1")
	r.Header.Set("Tailscale-User-Login", "owner")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 204 {
		t.Fatal("proxy failure")
	}
}
