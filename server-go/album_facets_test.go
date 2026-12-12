package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
)

func TestAlbumArtistRoleUsesVisibleCreditsPostgres(t *testing.T) {
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, pool, albumFacetsFixtureSQL)
	const id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const alias = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	const library = "dddddddd-dddd-dddd-dddd-dddddddddddd"
	scanJobsSQL(t, ctx, pool, `
 INSERT INTO artists(id,name,name_key) VALUES
 ('aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','Same Name','same name'),
 ('bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb','Former Credit','former credit'),
 ('cccccccc-cccc-cccc-cccc-cccccccccccc','Same Name','same name');
 INSERT INTO artist_redirects VALUES ('bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa');
 INSERT INTO libraries(id,name,root,root_identity,status,scan_report,catalog_revision)
 VALUES ('dddddddd-dddd-dddd-dddd-dddddddddddd','Second library','synthetic:second','synthetic','complete','{}',1);
 INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,catalog_duplicate,tags,raw_tags,search_text,added_at)
 SELECT 'z-lyricist','dddddddd-dddd-dddd-dddd-dddddddddddd',release_track_id,relative_path,size,mtime_ns,content_hash,status,false,tags,raw_tags,search_text,added_at
 FROM file_assets WHERE id='a';
 INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,catalog_duplicate,tags,raw_tags,search_text,added_at)
 SELECT extra.id,extra.library,release_track_id,extra.id||'.flac',size,mtime_ns,content_hash,extra.status,extra.duplicate,tags,raw_tags,search_text,added_at
 FROM file_assets CROSS JOIN (VALUES ('private-b','private','available',false),('duplicate-b','public','available',true),('missing-b','public','missing',false)) AS extra(id,library,status,duplicate)
 WHERE file_assets.id='b';
 UPDATE track_artists SET artist_id='aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa',credited_name='Same Name',name_key='same name'
 WHERE asset_id='b' AND role='primary';
 INSERT INTO track_artists(asset_id,release_track_id,artist_id,role,position,credited_name,name_key,source)
 SELECT f.id,f.release_track_id,credit.artist,credit.role,0,'Same Name','same name','file'
 FROM file_assets f JOIN (VALUES
 ('a','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','composer'),
 ('b','cccccccc-cccc-cccc-cccc-cccccccccccc','composer'),('c','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','composer'),
 ('c','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','remixer'),('d','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','composer'),
 ('e','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','composer'),('g','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','composer'),
 ('h','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','composer'),('private-b','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','composer'),
 ('duplicate-b','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','composer'),('missing-b','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','composer'),
 ('z-lyricist','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa','lyricist')) AS credit(asset,artist,role) ON credit.asset=f.id;`)
	digest := sha256.Sum256([]byte("synthetic-role-reader"))
	scanJobsSQL(t, ctx, pool, `INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked) VALUES('fixture','reader',$1,$2,false)`,
		hex.EncodeToString(digest[:]), []string{"public", library, "offline", "new"})
	s := newServer(pool, "synthetic-role-admin", nil)
	request := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer synthetic-role-reader")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		role, extra string
		total       int
		ids         []string
	}{
		{"composer", "&sort=title", 2, []string{"ra", "rc"}},
		{"composer", "&sort=title&offset=1&limit=1", 2, []string{"rc"}},
		{"composer", "&sort=play_count&limit=1", 2, []string{"ra"}},
		{"remixer", "", 1, []string{"rc"}},
		{"lyricist", "&library_id=" + library, 1, []string{"ra"}},
		{"composer", "&library_id=" + library, 0, nil},
		{"conductor", "", 0, nil},
	} {
		w := request("/api/browse/albums?artist_id=" + alias + "&artist_role=" + url.QueryEscape(tc.role) + tc.extra)
		var got struct {
			Total int
			Items []struct{ ID string }
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("role %s returned %d: %s", tc.role, w.Code, w.Body.String())
		}
		var ids []string
		for _, item := range got.Items {
			ids = append(ids, item.ID)
		}
		if got.Total != tc.total || !reflect.DeepEqual(ids, tc.ids) {
			t.Fatalf("role %s%s: total=%d IDs=%v; want %d %v", tc.role, tc.extra, got.Total, ids, tc.total, tc.ids)
		}
	}
	if w := request("/api/browse/albums?artist_role=composer"); w.Code != 422 {
		t.Fatalf("missing artist ID returned %d", w.Code)
	}
	w := request("/api/browse/artists/" + id)
	var detail struct{ Roles map[string]int }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail.Roles["composer"] != 2 {
		t.Fatalf("role count included an invisible or duplicate asset: %d %s", w.Code, w.Body.String())
	}
}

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
