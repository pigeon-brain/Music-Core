package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"testing"
	"time"
)

func TestAlbumNavigationBrowserPostgres(t *testing.T) {
	node, worker := os.Getenv("MUSIC_GO_NAVIGATION_BROWSER_NODE"), os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if node == "" || worker == "" {
		t.Skip("requires Chromium/Node, disposable PostgreSQL, and the built standalone Core")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	id := func(n int) string { return fmt.Sprintf("f0000000-0000-4000-8000-%012d", n) }
	const token = "synthetic-navigation-browser-owner"
	library, session := id(1), id(2)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
 VALUES($1,'Synthetic',$2,$3,'complete','{}')`, library, directory, root.identity)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	execSQL := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("synthetic navigation catalog setup failed: %v", err)
		}
	}
	addTrack := func(i, n, year int, title, album string) string {
		t.Helper()
		asset := id(2000 + i)
		recording, track, release := id(3000+i), id(4000+i), id(100+n)
		execSQL(`INSERT INTO recordings(id) VALUES($1)`, recording)
		execSQL(`INSERT INTO release_tracks(id,release_id,recording_id) VALUES($1,$2,$3)`, track, release, recording)
		tags := map[string]any{"title": title, "album": album, "artist": []string{"Synthetic ensemble"},
			"album_artist": []string{"Synthetic ensemble"}, "track_number": 1, "disc_number": 1, "year": year, "duration": 30, "codec": "wav"}
		if i == 80 {
			tags["track_number"] = 2
		}
		raw, _ := json.Marshal(tags)
		execSQL(`INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,tags,raw_tags,search_text,added_at)
 VALUES($1,$2,$3,$4,'192','1',$1,'available',$5::jsonb,'{}',$6,'2026-01-15T00:00:00Z')`, asset, library, track, asset+".wav", raw, normalized(title))
		if err := scanIndexArtists(ctx, tx, asset, library, tags, map[string]any{}); err != nil {
			t.Fatal(err)
		}
		if err := scanRefreshCatalog(ctx, tx, asset, tags); err != nil {
			t.Fatal(err)
		}
		return asset
	}
	const selected = 38
	var selectedAssets []string
	for i := 1; i <= 60; i++ {
		album := fmt.Sprintf("Synthetic Shelf %02d", i)
		year := 2025
		if i > 50 {
			year = 2024
		}
		release := id(100 + i)
		execSQL(`INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,$1,$3)`, release, library, album)
		asset := addTrack(i, i, year, album+" first", album)
		if i == selected {
			selectedAssets = []string{asset, addTrack(80, i, year, album+" second", album)}
		}
	}
	now := time.Now().UTC()
	execSQL(`UPDATE file_assets SET added_at=$1 WHERE id IN ($2,$3)`, now.Format(time.RFC3339), id(2004), id(2005))
	execSQL(`INSERT INTO core_user_state(user_id,recording_id,"values",version)
 VALUES ('owner',$1,'{"favorite":true}',1),('owner',$2,'{"favorite":true}',1),('owner',$3,'{"favorite":true}',1)`, id(3006), id(3007), id(3008))
	for _, history := range []struct{ track, days int }{{5, 2}, {6, 100}, {8, 2}} {
		execSQL(`INSERT INTO listen_events(event_id,user_id,recording_id,source,session_id,played_at,listened_seconds)
 VALUES($1,'owner',$2,'core-browser-endpoint',$3,$4,30)`, id(600+history.track), id(3000+history.track), session, now.AddDate(0, 0, -history.days).Format(time.RFC3339))
	}
	entries := []string{id(501), id(502), id(503), id(504)}
	assets := []string{id(2001), id(2002), id(2002), id(2003)}
	queue := make([]map[string]any, 0, len(entries))
	for i := range entries {
		queue = append(queue, map[string]any{"id": entries[i], "asset_id": assets[i]})
	}
	row := playbackNewRow(session, "owner", playbackDefaultSessionName, id(3), time.Now())
	row["queue"], row["current_entry_id"], row["desired_state"] = queue, entries[0], "paused"
	if err := playbackInsertSession(ctx, tx, row); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	first := startCompilationCoreProcess(t, ctx, pool, worker, directory, token)
	path := "/api/playback/sessions/" + session
	before := compilationCoreHTTP(t, first, http.MethodGet, path, "Bearer "+token, nil, 200)
	if err := first.stop(); err != nil {
		t.Fatal(err)
	}
	core := startCompilationCoreProcess(t, ctx, pool, worker, directory, token)
	after := compilationCoreHTTP(t, core, http.MethodGet, path, "Bearer "+token, nil, 200)
	if first.pid == core.pid || !reflect.DeepEqual(before["queue"], after["queue"]) {
		t.Fatal("expected a different Core process with the persisted queue")
	}
	t.Logf("observed Core PID change %d -> %d and exact persisted queue", first.pid, core.pid)
	if health := compilationCoreHTTP(t, core, http.MethodGet, "/health", "Bearer "+token, nil, 200); health["python_fallback"] != false {
		t.Fatal("expected standalone Go Core")
	}
	fixture, _ := json.Marshal(map[string]any{"session": session, "album": id(100 + selected), "targetAssets": selectedAssets,
		"entries": entries, "assets": assets, "firstPlay": id(2004), "rediscover": []string{id(2006), id(2007)}})
	check := exec.CommandContext(ctx, node, "tests/navigation-live-browser-check.mjs")
	check.Dir = "../controller"
	check.Env = append(os.Environ(), "MUSIC_GO_NAVIGATION_ORIGIN="+core.origin, "MUSIC_GO_NAVIGATION_TOKEN="+token, "MUSIC_GO_NAVIGATION_FIXTURE="+string(fixture))
	if output, err := check.CombinedOutput(); err != nil {
		t.Fatalf("navigation browser check failed: %v\n%s", err, output)
	} else {
		t.Log(string(output))
	}
}
