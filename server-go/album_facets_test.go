package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"
)

//go:embed album_facets_fixture.sql
var albumFacetsFixtureSQL string

//go:embed album_facets_fixture.json
var albumFacetsFixtureJSON []byte

func TestAlbumFacetsOriginalContractsPostgres(t *testing.T) {
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, pool, albumFacetsFixtureSQL)
	s := newServer(pool, "synthetic-facets-admin", nil)
	var cases []struct {
		Scope  []string
		Result json.RawMessage
	}
	if err := json.Unmarshal(albumFacetsFixtureJSON, &cases); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("synthetic-facets-reader"))
	auth := "Bearer synthetic-facets-reader"
	for _, c := range cases {
		scanJobsSQL(t, ctx, pool, `DELETE FROM api_tokens`)
		scanJobsSQL(t, ctx, pool, `INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked) VALUES('fixture','reader',$1,$2,false)`, hex.EncodeToString(digest[:]), c.Scope)
		r := httptest.NewRequest("GET", "/api/browse/album-facets?years_only=true", nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("facets returned %d: %s", w.Code, w.Body.String())
		}
		var actual, expected any
		if err := json.Unmarshal(w.Body.Bytes(), &actual); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(c.Result, &expected); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(actual, expected) {
			t.Fatalf("scope %v differs from original Python: got %s want %s", c.Scope, w.Body.String(), c.Result)
		}
		warm, err := s.prepareAlbumProjection(ctx, auth)
		if err != nil || warm["rebuilt"] != false || warm["count"] != nil || warm["scope_id"] != scopeID(c.Scope) {
			t.Fatalf("warm preparation changed contract: %v %v", warm, err)
		}
	}
	// Source changes invalidate the projection before the next authorized read.
	scanJobsSQL(t, ctx, pool, `UPDATE file_assets SET status='missing' WHERE id='a'; UPDATE libraries SET catalog_revision=catalog_revision+1 WHERE id='public'`)
	prepared, err := s.prepareAlbumProjection(ctx, auth)
	if err != nil || prepared["rebuilt"] != true || prepared["count"] != 3 {
		t.Fatalf("revision preparation failed: %v %v", prepared, err)
	}
	scanJobsSQL(t, ctx, pool, `UPDATE api_tokens SET library_ids='[]'`)
	value, err := s.albumFacets(ctx, auth)
	if err != nil {
		t.Fatal(err)
	}
	var empty map[string][]any
	if json.Unmarshal(value, &empty) != nil || len(empty) != 5 {
		t.Fatal("invalid empty scope")
	}
	for key, values := range empty {
		if len(values) != 0 {
			t.Fatalf("removed scope leaked %s", key)
		}
	}
	scanJobsSQL(t, ctx, pool, `UPDATE api_tokens SET revoked=true`)
	for _, route := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/browse/album-facets", 401}, {"POST", "/api/browse/album-projection", 401},
		{"POST", "/api/browse/album-facets", 405}, {"GET", "/api/browse/album-projection", 405},
	} {
		r := httptest.NewRequest(route.method, route.path, nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != route.status {
			t.Fatalf("route boundary %d != %d", w.Code, route.status)
		}
	}
}
