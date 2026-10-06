package main

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

//go:embed playlist_files_fixture.json
var playlistFilesFixture []byte

func TestPlaylistFilesActualPythonPostgres(t *testing.T) {
	var fixture struct {
		Libraries []string `json:"libraries"`
		Assets    []struct {
			ID, Library, Path, Status, LibraryStatus string
			Tags                                     json.RawMessage
		}
		Cases []struct {
			Name            string
			Input, Expected json.RawMessage
			Status          int
		}
	}
	// JSON names for asset fields are deliberately shared with the Python catalog.
	var raw struct {
		Libraries []string
		Assets    []map[string]any
		Cases     json.RawMessage
	}
	if err := json.Unmarshal(playlistFilesFixture, &raw); err != nil {
		t.Fatal(err)
	}
	fixture.Libraries = raw.Libraries
	if err := json.Unmarshal(raw.Cases, &fixture.Cases); err != nil {
		t.Fatal(err)
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	for _, lib := range fixture.Libraries {
		scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report,catalog_revision) VALUES($1,'Synthetic',$2,$3,'complete','{}',1)`, lib, "synthetic:"+lib, lib)
	}
	for _, a := range raw.Assets {
		tags, _ := json.Marshal(a["tags"])
		id, lib := a["id"].(string), a["library_id"].(string)
		scanJobsSQL(t, ctx, pool, `UPDATE libraries SET status=$2 WHERE id=$1`, lib, a["library_status"])
		scanJobsSQL(t, ctx, pool, `INSERT INTO recordings(id) VALUES($1)`, id)
		scanJobsSQL(t, ctx, pool, `INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,$3,'Synthetic')`, id, lib, id)
		scanJobsSQL(t, ctx, pool, `INSERT INTO release_tracks(id,release_id,recording_id) VALUES($1,$1,$1)`, id)
		scanJobsSQL(t, ctx, pool, `INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,tags,raw_tags,search_text,added_at) VALUES($1,$2,$1,$3,'1','1','synthetic',$4,$5,'{}','synthetic','2000')`, id, lib, a["path"], a["status"], tags)
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			in, err := parseM3UDocument(c.Input)
			var result map[string]any
			if err == nil {
				tx, e := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
				if e != nil {
					t.Fatal(e)
				}
				defer tx.Rollback(ctx)
				result, err = previewM3U(ctx, tx, principal{User: "synthetic-reader", Libraries: fixture.Libraries}, in)
			}
			if c.Status != 0 {
				if coreStatus(err) != c.Status {
					t.Fatalf("Python status %d: %v", c.Status, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			encoded, _ := json.Marshal(result)
			var actual, expected any
			_ = json.Unmarshal(encoded, &actual)
			_ = json.Unmarshal(c.Expected, &expected)
			if !reflect.DeepEqual(actual, expected) {
				t.Fatalf("Python preview contract differs\nactual: %s\nexpected: %s", encoded, c.Expected)
			}
		})
	}
}

func TestPlaylistFilesPostgresHTTP(t *testing.T) {
	ctx, s, _ := sourcePlaylistPostgresFixture(t)
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET relative_path='Album/Synthetic.flac',tags='{"title":"Synthetic title","artist":["Synthetic artist"],"duration":3.9}'`)
	owner := httptest.NewServer(s)
	defer owner.Close()
	request := func(path string, body any, status int) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(body)
		r, e := http.NewRequest("POST", owner.URL+path, bytes.NewReader(raw))
		if e != nil {
			t.Fatal(e)
		}
		r.Header.Set("Authorization", "Bearer "+sourcePlaylistTestReader)
		r.Header.Set("Content-Type", "application/json")
		response, e := owner.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		data, e := io.ReadAll(response.Body)
		if e != nil {
			t.Fatal(e)
		}
		if response.StatusCode != status {
			t.Fatalf("%s: %d want %d: %s", path, response.StatusCode, status, data)
		}
		var value map[string]any
		if e = json.Unmarshal(data, &value); e != nil {
			t.Fatal(e)
		}
		if status < 300 && response.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("M3U response cacheable")
		}
		return value
	}
	document := map[string]any{"content_base64": base64.StdEncoding.EncodeToString([]byte("#PLAYLIST:Synthetic\nAlbum/Synthetic.flac\nAlbum/Synthetic.flac")), "relative_library_id": sourcePlaylistTestLibrary}
	preview := request("/api/playlist-files/preview", document, 200)
	change := map[string]any{"document": document, "preview_revision": preview["revision"], "choices": []any{sourcePlaylistTestAsset, sourcePlaylistTestAsset}, "playlist_id": sourcePlaylistTestPlaylist, "operation_id": sourcePlaylistTestOperation, "user_id": "synthetic-reader", "name": "Synthetic imported"}
	// Rescan changes the receipt-bound preview before any write.
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET status='missing'`)
	request("/api/playlist-files/import", change, 409)
	preview = request("/api/playlist-files/preview", document, 200)
	change["preview_revision"] = preview["revision"]
	saved := request("/api/playlist-files/import", change, 200)
	if saved["version"] != float64(1) || len(saved["entries"].([]any)) != 2 {
		t.Fatal("duplicate import changed", saved)
	}
	// A lost-response replay returns its immutable receipt after a later rescan/edit.
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET status='available'`)
	scanJobsSQL(t, ctx, s.pool, `UPDATE playlists SET name='Later local name',version=2`)
	replayed := request("/api/playlist-files/import", change, 200)
	if !reflect.DeepEqual(saved, replayed) {
		t.Fatal("replay replaced immutable result", replayed)
	}
	change["name"] = "Changed receipt"
	request("/api/playlist-files/import", change, 409)
	change["name"] = "Synthetic imported"
	exported := request("/api/playlists/"+sourcePlaylistTestPlaylist+"/export-m3u", map[string]any{"expected_version": 2}, 200)
	want := "#EXTM3U\r\n#PLAYLIST:Later local name\r\n#EXTINF:3,Synthetic artist - Synthetic title\r\n./Album/Synthetic.flac\r\n#EXTINF:3,Synthetic artist - Synthetic title\r\n./Album/Synthetic.flac\r\n"
	if exported["text"] != want || exported["filename"] != "Later local name.m3u8" {
		t.Fatal("export document changed", exported)
	}
	request("/api/playlists/"+sourcePlaylistTestPlaylist+"/export-m3u", map[string]any{"expected_version": 1}, 409)
	request("/api/playlists/"+sourcePlaylistTestPlaylist+"/export-m3u", map[string]any{"expected_version": 2, "roots": []any{map[string]any{"library_id": sourcePlaylistTestLibrary, "root": "C:/Synthetic"}}}, 200)
	change["choices"] = []any{nil, sourcePlaylistTestAsset}
	request("/api/playlist-files/import", change, 422)
	// Valid document above the old 1 MiB generic JSON body limit must still work.
	document["content_base64"] = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("#synthetic comment\n", 65000) + "Album/Synthetic.flac"))
	request("/api/playlist-files/preview", document, 200)
	scanJobsSQL(t, ctx, s.pool, `UPDATE api_tokens SET library_ids='[]'`)
	request("/api/playlist-files/preview", document, 403)
	change["choices"] = []any{sourcePlaylistTestAsset, sourcePlaylistTestAsset}
	request("/api/playlist-files/import", change, 404)
	scanJobsSQL(t, ctx, s.pool, `UPDATE api_tokens SET revoked=true`)
	request("/api/playlist-files/preview", document, 401)
}
