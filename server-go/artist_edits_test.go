package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed artist_edits_fixture.json
var artistEditsFixture []byte

func TestArtistEditsActualPython(t *testing.T) {
	var f struct {
		Tags, Raw map[string]any
		Cases     []struct {
			Name, Mode                                 string
			Input, Evidence, Resolution, Old, Expected json.RawMessage
			Status                                     int
		}
		Validation []struct {
			Name, Mode      string
			Input, Expected json.RawMessage
			Status          int
		}
	}
	if e := tracksDecode(artistEditsFixture, &f); e != nil {
		t.Fatal(e)
	}
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var old *scanArtistIndexRow
			if e := tracksDecode(c.Old, &old); e != nil {
				t.Fatal(e)
			}
			in, e := parseArtistEdit(c.Input, c.Mode)
			if e != nil {
				t.Fatal(e)
			}
			var evidence any
			if len(c.Evidence) > 0 {
				if e = tracksDecode(c.Evidence, &evidence); e != nil {
					t.Fatal(e)
				}
			}
			var resolution *scanLocalArtistResolution
			if len(c.Resolution) > 0 {
				var v []any
				if e = tracksDecode(c.Resolution, &v); e != nil {
					t.Fatal(e)
				}
				r := scanLocalArtistResolution{known: map[string]bool{}, identified: map[string]string{}, literal: map[string]bool{}}
				for _, n := range v[0].([]any) {
					r.known[n.(string)] = true
				}
				for k, n := range v[1].(map[string]any) {
					r.identified[k] = n.(string)
				}
				for _, n := range v[2].([]any) {
					r.literal[n.(string)] = true
				}
				resolution = &r
			}
			next, _, e := artistEditedIndex(artistEditAsset{Tags: f.Tags, Raw: f.Raw, Index: old}, in, c.Mode, evidence, resolution)
			if c.Status != 0 {
				if coreStatus(e) != c.Status {
					t.Fatalf("status %d differs: %v", c.Status, e)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			stateImportTestEqual(t, next, c.Expected)
		})
	}
	for _, c := range f.Validation {
		t.Run(c.Name, func(t *testing.T) {
			in, e := parseArtistEdit(c.Input, c.Mode)
			if c.Status != 0 {
				if coreStatus(e) != c.Status {
					t.Fatalf("status differs: %v", e)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			out := map[string]any{"expected_version": in.Expected}
			if c.Mode == "credits" {
				out["credits"] = in.Credits
			}
			if c.Mode == "split" {
				out = map[string]any{"names": in.Names, "expected_revision": in.Revision}
			}
			stateImportTestEqual(t, out, c.Expected)
		})
	}
}

func artistEditFixture(t *testing.T) (context.Context, *server, string, string) {
	t.Helper()
	ctx, s, _ := sourcePlaylistPostgresFixture(t)
	cfg := s.pool.Config().Copy()
	cfg.MaxConns = 3
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(pool.Close)
	s.pool = pool
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_assets`)
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_sources`)
	tags := `{"artist":["Synthetic A & Synthetic B"],"title":"Synthetic","album":"Synthetic","duration":1}`
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET tags=$1::jsonb,raw_tags='{}'::json`, tags)
	other := "00000000-0000-4000-8000-000000000139"
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO recordings(id) VALUES($1)`, other)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO release_tracks(id,release_id,recording_id) VALUES($1,$2,$1)`, other, sourcePlaylistTestAsset)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,tags,raw_tags,search_text,added_at) VALUES($1,$2,$1,'other.flac','1','1','other','available',$3::jsonb,'{}','synthetic','2000')`, other, sourcePlaylistTestLibrary, tags)
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{sourcePlaylistTestAsset, other} {
		var v map[string]any
		_ = tracksDecode([]byte(tags), &v)
		if e = scanIndexArtists(ctx, tx, id, sourcePlaylistTestLibrary, v, map[string]any{}); e != nil {
			t.Fatal(e)
		}
		if e = scanRefreshCatalog(ctx, tx, id, v); e != nil {
			t.Fatal(e)
		}
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	return ctx, s, other, scanArtistIdentity("Synthetic A & Synthetic B", nil)
}
func artistEditHTTP(t *testing.T, s *server, method, path, auth string, body any, status int) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Authorization", auth)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s: %d expected %d: %s", method, path, w.Code, status, w.Body.String())
	}
	var out map[string]any
	if e := tracksDecode(w.Body.Bytes(), &out); e != nil {
		t.Fatal(e)
	}
	return out
}
func TestArtistEditsPostgresHTTP(t *testing.T) {
	ctx, s, other, artist := artistEditFixture(t)
	admin := "Bearer synthetic-source-playlist-admin-token"
	reader := "Bearer " + sourcePlaylistTestReader
	path := "/api/assets/" + sourcePlaylistTestAsset + "/artists"
	before := artistEditHTTP(t, s, http.MethodGet, path, reader, nil, 200)
	if before["version"].(json.Number).String() != "1" {
		t.Fatal(before)
	}
	in := map[string]any{"expected_version": 1, "credits": []any{map[string]any{"name": "Manual Synthetic", "role": "primary"}}}
	artistEditHTTP(t, s, http.MethodPut, path, reader, in, 403)
	after := artistEditHTTP(t, s, http.MethodPut, path, admin, in, 200)
	if after["manual"] != true || after["version"].(json.Number).String() != "2" {
		t.Fatal(after)
	}
	replay := artistEditHTTP(t, s, http.MethodPut, path, admin, in, 200)
	a, _ := json.Marshal(after)
	b, _ := json.Marshal(replay)
	if string(a) != string(b) {
		t.Fatal("manual retry changed row")
	}
	in["credits"] = nil
	artistEditHTTP(t, s, http.MethodPut, path, admin, in, 409)
	in["expected_version"] = 2
	artistEditHTTP(t, s, http.MethodPut, path, admin, in, 200)
	// Reads recheck grants, even when the index and artist page are cached.
	scanJobsSQL(t, ctx, s.pool, `UPDATE api_tokens SET library_ids='[]'`)
	artistEditHTTP(t, s, http.MethodGet, path, reader, nil, 404)
	scanJobsSQL(t, ctx, s.pool, `UPDATE api_tokens SET library_ids=$1::json`, `[`+`"`+sourcePlaylistTestLibrary+`"`+`]`)
	splitPath := "/api/browse/artists/" + artist + "/split"
	preview := artistEditHTTP(t, s, http.MethodGet, splitPath, admin, nil, 200)
	if preview["tracks"].(json.Number).String() != "2" {
		t.Fatal(preview)
	}
	input := map[string]any{"names": []string{"Synthetic A", "Synthetic B"}, "expected_revision": preview["revision"]}
	// Force a failure on the second source. First source/relations/catalog must
	// roll back with it; a split may never leave half an artist migrated.
	scanJobsSQL(t, ctx, s.pool, `CREATE FUNCTION reject_artist_edit() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN IF NEW.asset_id='`+other+`' THEN RAISE EXCEPTION 'synthetic failure'; END IF; RETURN NEW; END $f$`)
	scanJobsSQL(t, ctx, s.pool, `CREATE TRIGGER reject_artist_edit BEFORE UPDATE ON artist_indexes FOR EACH ROW EXECUTE FUNCTION reject_artist_edit()`)
	artistEditHTTP(t, s, http.MethodPost, splitPath, admin, input, 503)
	unchanged := artistEditHTTP(t, s, http.MethodGet, splitPath, admin, nil, 200)
	if unchanged["revision"] != preview["revision"] {
		t.Fatal("failed split changed committed revision")
	}
	scanJobsSQL(t, ctx, s.pool, `DROP TRIGGER reject_artist_edit ON artist_indexes`)
	owner := httptest.NewServer(s)
	defer owner.Close()
	var wait sync.WaitGroup
	codes := make(chan int, 2)
	for n := 0; n < 2; n++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			raw, _ := json.Marshal(input)
			req, _ := http.NewRequest(http.MethodPost, owner.URL+splitPath, bytes.NewReader(raw))
			req.Header.Set("Authorization", admin)
			res, e := http.DefaultClient.Do(req)
			if e != nil {
				codes <- 0
				return
			}
			defer res.Body.Close()
			codes <- res.StatusCode
		}()
	}
	wait.Wait()
	close(codes)
	ok, conflict := 0, 0
	for code := range codes {
		if code == 200 {
			ok++
		}
		if code == 409 {
			conflict++
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("competing splits: success %d conflict %d", ok, conflict)
	}
	var count int
	if e := s.pool.QueryRow(ctx, `SELECT count(*) FROM track_artists WHERE source='manual'`).Scan(&count); e != nil || count != 4 {
		t.Fatalf("split relations %d: %v", count, e)
	}
	// A new owner sees durable edits with no in-memory dependency.
	fresh := newServer(s.pool, "synthetic-source-playlist-admin-token", nil)
	restored := artistEditHTTP(t, fresh, http.MethodGet, path, admin, nil, 200)
	if restored["manual"] != true {
		t.Fatal(restored)
	}
	credits := restored["artist_credits"].([]any)
	if len(credits) != 2 {
		t.Fatal(restored)
	}
	evidence := map[string]any{"expected_version": restored["version"]}
	reset := artistEditHTTP(t, s, http.MethodDelete, "/api/assets/"+sourcePlaylistTestAsset+"/artist-evidence", admin, evidence, 200)
	if reset["version"] != restored["version"] {
		t.Fatal("empty evidence reset rewrote index")
	}
	// Concurrent scanner-shaped lock order completes while editing; no inversion.
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, `SELECT id FROM libraries WHERE id=$1 FOR UPDATE`, sourcePlaylistTestLibrary); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.artistCreditRequest(ctx, admin, sourcePlaylistTestAsset, "credits", artistEditInput{Expected: 4, Credits: nil})
		done <- err
	}()
	timeout, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if _, e = tx.Exec(timeout, `SELECT id FROM file_assets WHERE id=$1 FOR UPDATE`, sourcePlaylistTestAsset); e != nil {
		t.Fatal("edit locked source before library", e)
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case e = <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("edit did not resume")
	}
	if !strings.Contains(restored["artist_display"].([]any)[0].(string), " & ") {
		t.Fatal("source display changed")
	}
}
