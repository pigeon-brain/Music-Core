package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed state_import_fixture.json
var stateImportFixture []byte

func stateImportTestEqual(t *testing.T, actual any, expected json.RawMessage) {
	t.Helper()
	raw, e := json.Marshal(actual)
	if e != nil {
		t.Fatal(e)
	}
	var a, b any
	_ = json.Unmarshal(raw, &a)
	_ = json.Unmarshal(expected, &b)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("Python contract differs\nactual %s\nexpected %s", raw, expected)
	}
}
func TestStateImportActualPythonDocument(t *testing.T) {
	var f struct {
		Documents []struct {
			Name            string
			Input, Expected json.RawMessage
			Status          int
		}
	}
	if e := json.Unmarshal(stateImportFixture, &f); e != nil {
		t.Fatal(e)
	}
	for _, c := range f.Documents {
		t.Run(c.Name, func(t *testing.T) {
			in, e := parseStateImportInput(c.Input, "musicbee")
			var rows []any
			var fields []string
			var kind string
			if e == nil {
				rows, fields, kind, e = parseMusicBeeDocument(in)
			}
			if c.Status != 0 {
				if coreStatus(e) != c.Status {
					t.Fatalf("Python status %d differs: %v", c.Status, e)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			stateImportTestEqual(t, map[string]any{"rows": rows, "fields": fields, "kind": kind}, c.Expected)
		})
	}
}
func TestStateImportActualPythonMatchingPostgres(t *testing.T) {
	var f struct {
		Library string
		Assets  []struct{ ID, Path, Status, Hash string }
		Matches []struct {
			Name, LibraryStatus string
			Snapshot, Expected  json.RawMessage
			Status              int
			Denied              bool
		}
	}
	// The fixture uses snake_case for library_status.
	var raw struct {
		Library string
		Assets  []struct{ ID, Path, Status, Hash string }
		Matches []json.RawMessage
	}
	if e := json.Unmarshal(stateImportFixture, &raw); e != nil {
		t.Fatal(e)
	}
	f.Library, f.Assets = raw.Library, raw.Assets
	ctx, pool := bootstrapPostgresFixture(t)
	if e := initializeStandaloneDatabase(ctx, pool); e != nil {
		t.Fatal(e)
	}
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report,catalog_revision) VALUES($1,'Synthetic','synthetic:','synthetic','complete','{}',1)`, f.Library)
	scanJobsSQL(t, ctx, pool, `INSERT INTO remote_sources(library_id,kind,url,username,credential,enabled,generation) VALUES($1,'navidrome','http://synthetic.invalid','synthetic','unused',true,1)`, f.Library)
	for _, a := range f.Assets {
		scanJobsSQL(t, ctx, pool, `INSERT INTO recordings(id) VALUES($1)`, a.ID)
		scanJobsSQL(t, ctx, pool, `INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,$1,'Synthetic')`, a.ID, f.Library)
		scanJobsSQL(t, ctx, pool, `INSERT INTO release_tracks(id,release_id,recording_id) VALUES($1,$1,$1)`, a.ID)
		scanJobsSQL(t, ctx, pool, `INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,tags,raw_tags,search_text,added_at) VALUES($1,$2,$1,$3,'1','1',$4,$5,'{}','{}','synthetic','2000')`, a.ID, f.Library, a.Path, a.Hash, a.Status)
		scanJobsSQL(t, ctx, pool, `INSERT INTO remote_assets(asset_id,source_id,external_id,revision) VALUES($1,$2,$3,$4)`, a.ID, f.Library, "external-"+a.ID, a.Hash)
	}
	scanJobsSQL(t, ctx, pool, `INSERT INTO provider_mappings(id,instance,external_id,asset_id,method) VALUES('synthetic-mapping','navidrome-primary','mapped-song',$1,'manual')`, f.Assets[0].ID)
	scanJobsSQL(t, ctx, pool, `INSERT INTO provider_user_state(instance,user_id,asset_id,"values",fetched_at) VALUES('synthetic-state-import','synthetic-reader',$1,'{"favorite":true,"rating":2.5,"navidrome_play_count":8}','2000')`, f.Assets[0].ID)
	for _, record := range raw.Matches {
		var c struct {
			Name               string
			LibraryStatus      string `json:"library_status"`
			Snapshot, Expected json.RawMessage
			Status             int
			Denied             bool
		}
		if e := json.Unmarshal(record, &c); e != nil {
			t.Fatal(e)
		}
		t.Run(c.Name, func(t *testing.T) {
			scanJobsSQL(t, ctx, pool, `UPDATE libraries SET status=$2 WHERE id=$1`, f.Library, c.LibraryStatus)
			var snapshot map[string]any
			if e := tracksDecode(c.Snapshot, &snapshot); e != nil {
				t.Fatal(e)
			}
			actor := principal{User: "synthetic-reader", Libraries: []string{f.Library}}
			if c.Denied {
				actor.Libraries = []string{}
			}
			tx, e := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
			if e != nil {
				t.Fatal(e)
			}
			rows, e := matchStateImport(ctx, tx, actor, snapshot, false)
			_ = tx.Rollback(ctx)
			if c.Status != 0 {
				if coreStatus(e) != c.Status {
					t.Fatalf("Python status %d differs: %v", c.Status, e)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			revision, e := stateImportDigest(rows)
			if e != nil {
				t.Fatal(e)
			}
			stateImportTestEqual(t, map[string]any{"rows": rows, "summary": stateImportSummary(rows), "revision": revision}, c.Expected)
		})
	}
}
func TestStateImportPostgresHTTPAtomicApply(t *testing.T) {
	ctx, s, _ := sourcePlaylistPostgresFixture(t)
	// Let concurrent HTTP applies acquire distinct transactions; a one-connection
	// fixture would serialize before the job/instance fences are exercised.
	config := s.pool.Config().Copy()
	config.MaxConns = 3
	concurrent, e := pgxpool.NewWithConfig(ctx, config)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(concurrent.Close)
	s.pool = concurrent
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_assets`)
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_sources`)
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET relative_path='Album/Synthetic.flac'`)
	owner := httptest.NewServer(s)
	defer owner.Close()
	request := func(method, path, token string, body any, status int) map[string]any {
		t.Helper()
		var payload []byte
		if body != nil {
			payload, _ = json.Marshal(body)
		}
		r, e := http.NewRequest(method, owner.URL+path, bytes.NewReader(payload))
		if e != nil {
			t.Fatal(e)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		response, e := owner.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		raw, e := io.ReadAll(response.Body)
		if e != nil {
			t.Fatal(e)
		}
		if response.StatusCode != status {
			t.Fatalf("%s status %d want %d: %s", path, response.StatusCode, status, raw)
		}
		if response.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("private import response cacheable")
		}
		var result map[string]any
		if e = json.Unmarshal(raw, &result); e != nil {
			t.Fatal(e)
		}
		return result
	}
	document := func(text string) map[string]any {
		return map[string]any{"library_id": sourcePlaylistTestLibrary, "content_base64": base64.StdEncoding.EncodeToString([]byte(text))}
	}
	preview := func(text string) map[string]any {
		return request("POST", "/api/imports/musicbee/preview", sourcePlaylistTestReader, document(text), 200)
	}
	one := "Path,Love,Rating,Play Count,Last Played\nAlbum/Synthetic.flac,yes,3.5,7,2000-01-02T00:00:00Z"
	job := preview(one)
	id := job["id"].(string)
	revision := job["revision"]
	if bytes.Contains(mustStateImportJSON(t, job), []byte("asset_hash")) || bytes.Contains(mustStateImportJSON(t, job), []byte("previous")) {
		t.Fatal("preview disclosed internal state")
	}
	request("POST", "/api/imports/"+id+"/apply", sourcePlaylistTestReader, map[string]any{"revision": strings.Repeat("0", 64)}, 409)
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET content_hash='changed'`)
	request("POST", "/api/imports/"+id+"/apply", sourcePlaylistTestReader, map[string]any{"revision": revision}, 409)
	var count int
	if e := s.pool.QueryRow(ctx, `SELECT count(*) FROM provider_user_state`).Scan(&count); e != nil || count != 0 {
		t.Fatal("failed apply wrote state", count, e)
	}
	job = preview(one)
	id = job["id"].(string)
	revision = job["revision"]
	// Concurrent requests share the durable result and never inflate history.
	var wg sync.WaitGroup
	results := make(chan map[string]any, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- request("POST", "/api/imports/"+id+"/apply", sourcePlaylistTestReader, map[string]any{"revision": revision}, 200)
		}()
	}
	wg.Wait()
	close(results)
	var first map[string]any
	for result := range results {
		if first == nil {
			first = result
		} else if !reflect.DeepEqual(first, result) {
			t.Fatal("retry receipts differ")
		}
	}
	if first["applied"] != float64(1) || first["source_writes"] != float64(0) {
		t.Fatal(first)
	}
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET content_hash='changed-again'`)
	request("POST", "/api/imports/"+id+"/apply", sourcePlaylistTestReader, map[string]any{"revision": revision}, 200)
	status := request("GET", "/api/imports/status", sourcePlaylistTestReader, nil, 200)
	if len(status["items"].([]any)) != 1 {
		t.Fatal("completion receipt absent", status)
	}
	job = preview("Path,Love,Rating,Play Count\nAlbum/Synthetic.flac,false,1,2\nUnknown.flac,true,5,1")
	id = job["id"].(string)
	request("POST", "/api/imports/"+id+"/apply", sourcePlaylistTestReader, map[string]any{"revision": job["revision"]}, 409)
	request("POST", "/api/imports/"+id+"/apply", sourcePlaylistTestReader, map[string]any{"revision": job["revision"], "skip_unmatched": true}, 200)
	var state []byte
	if e := s.pool.QueryRow(ctx, `SELECT "values" FROM provider_user_state WHERE user_id='synthetic-reader'`).Scan(&state); e != nil {
		t.Fatal(e)
	}
	var values map[string]any
	_ = json.Unmarshal(state, &values)
	if values["favorite"] != true || values["rating"] != 3.5 || values["imported_play_count"] != float64(7) {
		t.Fatal("empty/smaller import erased history", values)
	}
	for i := 0; i < 6; i++ {
		preview(one)
	}
	if e := s.pool.QueryRow(ctx, `SELECT count(*) FROM state_imports WHERE user_id='synthetic-reader'`).Scan(&count); e != nil || count != 5 {
		t.Fatal("preview retention exceeded", count, e)
	}
	job = preview(one)
	id = job["id"].(string)
	scanJobsSQL(t, ctx, s.pool, `UPDATE state_imports SET created_at=$2 WHERE id=$1`, id, subsonicPythonStamp(time.Now().UTC().Add(-25*time.Hour)))
	request("GET", "/api/imports/"+id, sourcePlaylistTestReader, nil, 410)
	job = preview(one)
	id = job["id"].(string)
	scanJobsSQL(t, ctx, s.pool, `UPDATE api_tokens SET library_ids='[]'`)
	request("GET", "/api/imports/"+id, sourcePlaylistTestReader, nil, 403)
	if len(request("GET", "/api/imports/status", sourcePlaylistTestReader, nil, 200)["items"].([]any)) != 0 {
		t.Fatal("receipt leaked revoked library")
	}
	scanJobsSQL(t, ctx, s.pool, `UPDATE api_tokens SET revoked=true`)
	request("POST", "/api/imports/"+id+"/apply", sourcePlaylistTestReader, map[string]any{"revision": job["revision"]}, 401)
}
func mustStateImportJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, e := json.Marshal(value)
	if e != nil {
		t.Fatal(e)
	}
	return raw
}

func TestStateImportProviderPostgresLateFences(t *testing.T) {
	for _, mutation := range []string{"none", "revoke", "generation"} {
		t.Run(mutation, func(t *testing.T) {
			ctx, s, _ := sourcePlaylistPostgresFixture(t)
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/rest/search3.view" || r.ParseForm() != nil || r.FormValue("u") != "synthetic-user" {
					http.Error(w, "unexpected write", 400)
					return
				}
				songs := []any{}
				if r.FormValue("songOffset") == "0" {
					close(entered)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
					songs = append(songs, map[string]any{"id": "synthetic-song", "title": "Synthetic", "starred": "2000", "userRating": 3.5, "playCount": 8})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"subsonic-response": map[string]any{"status": "ok", "searchResult3": map[string]any{"song": songs}}})
			}))
			defer provider.Close()
			scanJobsSQL(t, ctx, s.pool, `UPDATE remote_sources SET url=$1`, provider.URL)
			in := stateImportInput{Library: sourcePlaylistTestLibrary, Username: "synthetic-user", Password: "synthetic-provider-password"}
			type answer struct {
				result map[string]any
				err    error
			}
			done := make(chan answer, 1)
			go func() {
				result, e := s.previewStateImport(ctx, "Bearer "+sourcePlaylistTestReader, "navidrome", in)
				done <- answer{result, e}
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("provider did not start")
			}
			probe, stop := context.WithTimeout(ctx, 500*time.Millisecond)
			query := `UPDATE libraries SET catalog_revision=catalog_revision+1`
			if mutation == "revoke" {
				query = `UPDATE api_tokens SET revoked=true`
			}
			if mutation == "generation" {
				query = `UPDATE remote_sources SET generation=generation+1`
			}
			_, e := s.pool.Exec(probe, query)
			stop()
			unblock()
			if e != nil {
				t.Fatal("provider held the sole DB connection", e)
			}
			var response answer
			select {
			case response = <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("provider did not finish")
			}
			if mutation == "revoke" {
				if !errors.Is(response.err, errUnauthorized) {
					t.Fatal("late revoke ignored", response.err)
				}
			} else if mutation == "generation" {
				if coreStatus(response.err) != 409 {
					t.Fatal("late generation ignored", response.err)
				}
			} else {
				if response.err != nil {
					t.Fatal(response.err)
				}
				if response.result["summary"].(map[string]any)["matched"] != 1 {
					t.Fatal("remote ID without path failed", response.result)
				}
				raw := mustStateImportJSON(t, response.result)
				if bytes.Contains(raw, []byte(in.Password)) || bytes.Contains(raw, []byte("credential")) {
					t.Fatal("credentials entered preview")
				}
				var snapshot []byte
				if e = s.pool.QueryRow(ctx, `SELECT snapshot FROM state_imports`).Scan(&snapshot); e != nil {
					t.Fatal(e)
				}
				if bytes.Contains(snapshot, []byte(in.Password)) || bytes.Contains(snapshot, []byte("password")) {
					t.Fatal("credentials persisted")
				}
				tx, e := s.pool.Begin(ctx)
				if e != nil {
					t.Fatal(e)
				}
				actor, e := s.stateImportActor(ctx, tx, "Bearer "+sourcePlaylistTestReader, true)
				if e != nil {
					t.Fatal(e)
				}
				result, e := applyStateImport(ctx, tx, actor, response.result["id"].(string), response.result["revision"].(string), false)
				if e != nil {
					t.Fatal(e)
				}
				if e = tx.Commit(ctx); e != nil {
					t.Fatal(e)
				}
				if result.(map[string]any)["applied"] != 1 {
					t.Fatal(result)
				}
			}
			if mutation != "none" {
				var count int
				if e = s.pool.QueryRow(ctx, `SELECT count(*) FROM state_imports`).Scan(&count); e != nil || count != 0 {
					t.Fatal("failed late check created job", count, e)
				}
			}
		})
	}
}

func TestStateImportPostgresCompletionFailureRollback(t *testing.T) {
	ctx, s, _ := sourcePlaylistPostgresFixture(t)
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_assets`)
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_sources`)
	in := stateImportInput{Library: sourcePlaylistTestLibrary, Source: "MusicBee", Encoding: "auto", Delimiter: "auto", RatingScale: 5, DateFormat: "dmy", Offset: 540, Content: base64.StdEncoding.EncodeToString([]byte("Path,Love\nsynthetic,true"))}
	job, e := s.previewStateImport(ctx, "Bearer "+sourcePlaylistTestReader, "musicbee", in)
	if e != nil {
		t.Fatal(e)
	}
	scanJobsSQL(t, ctx, s.pool, `CREATE FUNCTION synthetic_import_receipt_failure() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic receipt failure'; END $$`)
	scanJobsSQL(t, ctx, s.pool, `CREATE TRIGGER synthetic_import_receipt_failure BEFORE INSERT ON state_import_receipts FOR EACH ROW EXECUTE FUNCTION synthetic_import_receipt_failure()`)
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	actor, e := s.stateImportActor(ctx, tx, "Bearer "+sourcePlaylistTestReader, true)
	if e != nil {
		t.Fatal(e)
	}
	_, e = applyStateImport(ctx, tx, actor, job["id"].(string), job["revision"].(string), false)
	_ = tx.Rollback(ctx)
	if e == nil {
		t.Fatal("receipt write unexpectedly succeeded")
	}
	var count int
	var status string
	if e = s.pool.QueryRow(ctx, `SELECT count(*) FROM provider_user_state`).Scan(&count); e != nil || count != 0 {
		t.Fatal("failed receipt left provider state", count, e)
	}
	if e = s.pool.QueryRow(ctx, `SELECT status FROM state_imports WHERE id=$1`, job["id"]).Scan(&status); e != nil || status != "preview" {
		t.Fatal("failed receipt changed job", status, e)
	}
}
