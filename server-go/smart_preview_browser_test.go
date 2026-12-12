package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestSmartStoragePreviewBrowserPostgres(t *testing.T) {
	node, binary := os.Getenv("MUSIC_GO_NAVIGATION_BROWSER_NODE"), os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if node == "" || binary == "" {
		t.Skip("requires Chromium/Node, disposable PostgreSQL, and the built standalone Core")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	id := func(n int) string { return fmt.Sprintf("f0000000-0000-4000-8000-%012d", n) }
	const token = "synthetic-smart-preview-browser-owner"
	library, release := id(1), id(2)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
		VALUES($1,'Synthetic',$2,$3,'complete','{}')`, library, directory, root.identity)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	insert := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	insert(`INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,'synthetic','Synthetic')`, release, library)
	now := time.Now().UTC()
	for i, track := range []struct {
		title    string
		size     string
		ageDays  int
		favorite bool
		played   bool
	}{
		{"A Recent Known", "1048576", 3, true, false},
		{"B Recent Unknown", "0", 4, false, false},
		{"C Recent Known", "3145728", 5, false, false},
		{"D Recent Played", "8388608", 5, true, true},
		{"E Old Favorite", "8388608", 120, true, false},
	} {
		asset, recording, releaseTrack := id(100+i), id(200+i), id(300+i)
		insert(`INSERT INTO recordings(id) VALUES($1)`, recording)
		insert(`INSERT INTO release_tracks(id,release_id,recording_id) VALUES($1,$2,$3)`, releaseTrack, release, recording)
		tags := map[string]any{"title": track.title, "album": "Synthetic", "artist": []string{"Synthetic"}, "favorite": track.favorite}
		raw, _ := json.Marshal(tags)
		insert(`INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,tags,raw_tags,search_text,added_at)
			VALUES($1,$2,$3,$4,$5,'1',$1,'available',$6::jsonb,'{}',$7,$8)`,
			asset, library, releaseTrack, asset+".wav", track.size, raw, track.title,
			now.AddDate(0, 0, -track.ageDays).Format(time.RFC3339))
		if err := scanIndexArtists(ctx, tx, asset, library, tags, map[string]any{}); err != nil {
			t.Fatal(err)
		}
		if err := scanRefreshCatalog(ctx, tx, asset, tags); err != nil {
			t.Fatal(err)
		}
		if track.played {
			insert(`INSERT INTO listen_events(event_id,user_id,recording_id,source,session_id,played_at,listened_seconds)
				VALUES($1,'owner',$2,'synthetic','synthetic',$3,30)`, id(400+i), recording, now.AddDate(0, 0, -1).Format(time.RFC3339))
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	core := startCompilationCoreProcess(t, ctx, pool, binary, directory, token)
	if health := compilationCoreHTTP(t, core, http.MethodGet, "/health", "Bearer "+token, nil, 200); health["python_fallback"] != false {
		t.Fatal("expected standalone Go Core")
	}
	check := exec.CommandContext(ctx, node, "tests/smart-preview-live-browser-check.mjs")
	check.Dir = "../controller"
	check.Env = append(os.Environ(), "MUSIC_GO_NAVIGATION_ORIGIN="+core.origin, "MUSIC_GO_NAVIGATION_TOKEN="+token)
	if output, err := check.CombinedOutput(); err != nil {
		t.Fatalf("smart preview browser check failed: %v\n%s", err, output)
	} else {
		t.Log(string(output))
	}
	var playlists int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM playlists`).Scan(&playlists); err != nil || playlists != 0 {
		t.Fatalf("preview mutated playlists: count %d, error %v", playlists, err)
	}
}
