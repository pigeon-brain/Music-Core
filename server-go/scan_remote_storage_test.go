package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// All storage is isolated in a disposable database/schema, never a media clone.
func TestScanRemotePostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable database")
	}
	const schema = "probe_scan_remote"
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.MaxConns, cfg.MinConns = 1, 0
	ctx, stop := context.WithTimeout(context.Background(), 50*time.Second)
	defer stop()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA ` + schema)
	defer pool.Exec(context.Background(), `DROP SCHEMA `+schema+` CASCADE`)
	exec(`CREATE TABLE libraries(id varchar(36) PRIMARY KEY,name text NOT NULL,status text NOT NULL,last_scan text,scan_report json NOT NULL,catalog_revision integer NOT NULL,root text NOT NULL UNIQUE,root_identity text NOT NULL);
CREATE TABLE remote_sources(library_id varchar(36) PRIMARY KEY REFERENCES libraries(id),kind text NOT NULL,url text NOT NULL,username text NOT NULL,credential text NOT NULL,enabled boolean NOT NULL,generation integer NOT NULL,UNIQUE(url,username));
CREATE TABLE releases(id varchar(36) PRIMARY KEY,library_id varchar(36) NOT NULL REFERENCES libraries(id),grouping_key varchar(64) NOT NULL,title text NOT NULL,UNIQUE(library_id,grouping_key));
CREATE TABLE recordings(id varchar(36) PRIMARY KEY);
CREATE TABLE release_tracks(id varchar(36) PRIMARY KEY,release_id varchar(36) NOT NULL REFERENCES releases(id),recording_id varchar(36) NOT NULL REFERENCES recordings(id));
CREATE TABLE file_assets(id varchar(36) PRIMARY KEY,library_id varchar(36) NOT NULL REFERENCES libraries(id),release_track_id varchar(36) NOT NULL REFERENCES release_tracks(id),relative_path text NOT NULL,size varchar(30) NOT NULL,mtime_ns varchar(30) NOT NULL,content_hash varchar(64) NOT NULL,status text NOT NULL,catalog_duplicate boolean NOT NULL,tags jsonb NOT NULL,raw_tags json NOT NULL,search_text text NOT NULL,added_at text NOT NULL,UNIQUE(library_id,relative_path));
CREATE TABLE remote_assets(asset_id varchar(36) PRIMARY KEY REFERENCES file_assets(id),source_id varchar(36) NOT NULL REFERENCES remote_sources(library_id),external_id varchar(500) NOT NULL,revision varchar(64) NOT NULL,cover_id text,UNIQUE(source_id,external_id));
CREATE TABLE artists(id varchar(36) PRIMARY KEY,name text NOT NULL,name_key text NOT NULL,musicbrainz_id varchar(36) UNIQUE);
CREATE TABLE artist_indexes(asset_id varchar(36) PRIMARY KEY REFERENCES file_assets(id),source_hash varchar(64) NOT NULL,"values" json NOT NULL,file_credits json NOT NULL,override json,version integer NOT NULL);
CREATE TABLE track_artists(asset_id varchar(36) NOT NULL REFERENCES file_assets(id),role text NOT NULL,position integer NOT NULL,release_track_id varchar(36) NOT NULL REFERENCES release_tracks(id),artist_id varchar(36) NOT NULL REFERENCES artists(id),credited_name text NOT NULL,name_key text NOT NULL,source text NOT NULL,PRIMARY KEY(asset_id,role,position));
CREATE TABLE catalog_index(asset_id varchar(36) PRIMARY KEY REFERENCES file_assets(id),title text,artist text,album text,texts jsonb NOT NULL);
CREATE TABLE playback_sessions(id text PRIMARY KEY,version integer NOT NULL,queue_version integer NOT NULL);
CREATE TABLE scan_jobs(id text PRIMARY KEY,library_id text NOT NULL,status text NOT NULL,created_at text NOT NULL,finished_at text,progress json NOT NULL,error text);
CREATE TABLE scan_job_requests(job_id text PRIMARY KEY REFERENCES scan_jobs(id),operation json NOT NULL,source_fingerprint varchar NOT NULL,initiator varchar,retry_of text UNIQUE REFERENCES scan_jobs(id));
CREATE TABLE core_user_state(recording_id varchar(36) PRIMARY KEY REFERENCES recordings(id),rating integer NOT NULL);
INSERT INTO libraries VALUES('remote','Synthetic remote','complete',NULL,'{}',1,'navidrome:remote','remote'),('other','Other library','complete',NULL,'{}',1,'synthetic:other','other');
INSERT INTO playback_sessions VALUES('session',1,1);`)
	backend, _ := url.Parse("http://127.0.0.1:1")
	s := newServer(pool, "synthetic-scan-admin", backend)
	s.remote = newRemoteSourcesRuntime()
	defer s.remote.close()
	const password = "synthetic-scan-password"
	sealed, err := sealSourceRegistryPassword(s.mediaSecret, "remote", password)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	songs := []map[string]any{
		{"id": "song-a", "title": "First", "albumId": "album", "album": "Synthetic Album", "artists": []any{map[string]any{"name": "Simon & Garfunkel"}, map[string]any{"name": "Artist, Literal"}}, "size": json.Number("9007199254740993"), "suffix": "flac", "coverArt": "cover-a"},
		{"id": "song-b", "title": "Second", "albumId": "album", "album": "Synthetic Album", "artist": "Other Artist", "suffix": "wav"},
		{"id": "song-c", "title": "Empty Artist", "albumId": "another", "album": "Another", "suffix": "flac"},
	}
	mode := "ok"
	var offsets []int
	var hook func()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ParseForm() != nil {
			t.Error("provider form")
		}
		digest := md5.Sum([]byte(password + r.Form.Get("s")))
		ping := r.URL.Path == "/rest/ping.view"
		probe := r.Form.Get("songCount") == "1"
		if r.Method != "POST" || !ping && r.URL.Path != "/rest/search3.view" || r.URL.RawQuery != "" || r.Form.Get("u") != "synthetic-user" && r.Form.Get("u") != "synthetic-new-user" || r.Form.Get("t") != hex.EncodeToString(digest[:]) || r.Form.Get("p") != "" || !ping && (r.Form.Get("songCount") != "500" && !probe || r.Form.Get("albumCount") != "0" || r.Form.Get("artistCount") != "0") {
			t.Error("scanner provider contract")
		}
		acquireCtx, cancel := context.WithTimeout(r.Context(), time.Second)
		conn, err := pool.Acquire(acquireCtx)
		cancel()
		if err != nil {
			t.Error("scan held DB lease during provider request")
		} else {
			conn.Release()
		}
		if ping {
			w.Write([]byte(`{"subsonic-response":{"status":"ok"}}`))
			return
		}
		offset, _ := strconv.Atoi(r.Form.Get("songOffset"))
		mu.Lock()
		offsets = append(offsets, offset)
		current := mode
		currentHook := hook
		data := append([]map[string]any(nil), songs...)
		mu.Unlock()
		if probe && len(data) > 1 {
			data = data[:1]
		}
		if currentHook != nil {
			currentHook()
		}
		if current == "fail-final" && offset > 0 {
			w.WriteHeader(503)
			return
		}
		if offset > 0 {
			if current == "duplicate" {
				data = data[:1]
			} else {
				data = nil
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"subsonic-response": map[string]any{"status": "ok", "searchResult3": map[string]any{"song": data}}})
	}))
	defer provider.Close()
	exec(`INSERT INTO remote_sources VALUES('remote','navidrome',$1,'synthetic-user',$2,true,1)`, provider.URL, sealed)
	resetRequests := func(newMode string) { mu.Lock(); mode = newMode; offsets = nil; hook = nil; mu.Unlock() }
	scan := func(expected map[string]int) {
		t.Helper()
		report, err := s.scanRemoteLibrary(ctx, "remote", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range expected {
			if report[k] != v {
				t.Fatalf("report %s=%v expected %d", k, report[k], v)
			}
		}
		if report["status"] != "complete" {
			t.Fatal("incomplete report")
		}
	}
	snapshot := func() string {
		t.Helper()
		parts := []string{}
		for _, table := range []string{"libraries", "releases", "recordings", "release_tracks", "file_assets", "remote_assets", "artists", "artist_indexes", "track_artists", "catalog_index", "playback_sessions", "core_user_state"} {
			var raw string
			if err := pool.QueryRow(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(a) ORDER BY to_jsonb(a)::text),'[]'::jsonb)::text FROM `+table+` a`).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			parts = append(parts, table+raw)
		}
		return strings.Join(parts, "\n")
	}
	var asset, track, recording string
	t.Run("first-complete-and-relations", func(t *testing.T) {
		scan(map[string]int{"added": 3, "updated": 0, "unchanged": 0, "missing": 0})
		if !reflect.DeepEqual(offsets, []int{0, 500}) {
			t.Fatal("short page must be followed by empty page")
		}
		if err := pool.QueryRow(ctx, `SELECT a.id,a.release_track_id,t.recording_id FROM file_assets a JOIN release_tracks t ON t.id=a.release_track_id WHERE a.relative_path='song-a'`).Scan(&asset, &track, &recording); err != nil {
			t.Fatal(err)
		}
		var size, hash, artist string
		var revision int
		if err := pool.QueryRow(ctx, `SELECT size,content_hash FROM file_assets WHERE id=$1`, asset).Scan(&size, &hash); err != nil || size != "9007199254740993" || hash != "" {
			t.Fatal("metadata size/hash changed")
		}
		if err := pool.QueryRow(ctx, `SELECT artist FROM catalog_index c JOIN file_assets a ON a.id=c.asset_id WHERE a.relative_path='song-c'`).Scan(&artist); err != nil || artist != "" {
			t.Fatal("empty artist scalar fallback")
		}
		if err := pool.QueryRow(ctx, `SELECT catalog_revision FROM libraries WHERE id='remote'`).Scan(&revision); err != nil || revision != 2 {
			t.Fatal("one atomic catalog epoch required")
		}
		var names []string
		rows, err := pool.Query(ctx, `SELECT credited_name FROM track_artists WHERE asset_id=$1 AND role='primary' ORDER BY position`, asset)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var name string
			rows.Scan(&name)
			names = append(names, name)
		}
		rows.Close()
		if !reflect.DeepEqual(names, []string{"Simon & Garfunkel", "Artist, Literal"}) {
			t.Fatalf("structured artist names changed: %v", names)
		}
		exec(`INSERT INTO core_user_state VALUES($1,5)`, recording)
	})
	t.Run("unchanged-and-user-provider-state", func(t *testing.T) {
		before := snapshot()
		mu.Lock()
		songs[0]["starred"] = "private"
		songs[0]["userRating"] = 5
		mu.Unlock()
		resetRequests("ok")
		scan(map[string]int{"added": 0, "updated": 0, "unchanged": 3, "missing": 0})
		// Successful scan times change; catalog/identities and shared raw state do not.
		var version int
		pool.QueryRow(ctx, `SELECT version FROM playback_sessions`).Scan(&version)
		if version != 2 {
			t.Fatal("unchanged scan changed playback revision")
		}
		if before == snapshot() {
			t.Fatal("scan timestamps were not persisted")
		}
		var raw string
		pool.QueryRow(ctx, `SELECT raw_tags::text FROM file_assets WHERE id=$1`, asset).Scan(&raw)
		if strings.Contains(raw, "private") || strings.Contains(raw, "userRating") {
			t.Fatal("private provider state leaked")
		}
	})
	t.Run("metadata-update-preserves-identity-and-empty-manual-override", func(t *testing.T) {
		exec(`UPDATE artist_indexes SET override='[]' WHERE asset_id=$1`, asset)
		mu.Lock()
		songs[0]["title"] = "Updated"
		songs[0]["albumId"] = "remapped"
		mu.Unlock()
		resetRequests("ok")
		scan(map[string]int{"added": 0, "updated": 1, "unchanged": 2, "missing": 0})
		var nextTrack, nextRecording, artist string
		var rating int
		err := pool.QueryRow(ctx, `SELECT a.release_track_id,t.recording_id,c.artist,u.rating FROM file_assets a JOIN release_tracks t ON t.id=a.release_track_id JOIN catalog_index c ON c.asset_id=a.id JOIN core_user_state u ON u.recording_id=t.recording_id WHERE a.id=$1`, asset).Scan(&nextTrack, &nextRecording, &artist, &rating)
		if err != nil || nextTrack != track || nextRecording != recording || rating != 5 || artist != "" {
			t.Fatal("scan changed identity, manual override or user rating")
		}
	})
	for _, badMode := range []string{"fail-final", "duplicate"} {
		t.Run(badMode+"-preserves-complete-catalog", func(t *testing.T) {
			resetRequests(badMode)
			before := snapshot()
			if _, err := s.scanRemoteLibrary(ctx, "remote", "", nil); err == nil {
				t.Fatal("bad page accepted")
			}
			if snapshot() != before {
				t.Fatal("failed retrieval changed catalog")
			}
		})
	}
	t.Run("source-change-fence", func(t *testing.T) {
		resetRequests("ok")
		before := snapshot()
		mu.Lock()
		hook = func() { exec(`UPDATE remote_sources SET generation=generation+1`) }
		mu.Unlock()
		_, err := s.scanRemoteLibrary(ctx, "remote", "", nil)
		if err == nil || scanFailureCodeOf(err) != scanSourceChanged {
			t.Fatal("source generation update was not fenced and classified")
		}
		if snapshot() != before {
			t.Fatal("source conflict changed catalog")
		}
		resetRequests("ok")
	})
	t.Run("writer-rollback-all-related-tables", func(t *testing.T) {
		mu.Lock()
		songs[0]["title"] = "Reject title"
		mu.Unlock()
		before := snapshot()
		exec(`ALTER TABLE file_assets ADD CONSTRAINT reject_scan_test CHECK(tags->>'title'<>'Reject title')`)
		if _, err := s.scanRemoteLibrary(ctx, "remote", "", nil); err == nil {
			t.Fatal("constraint failure ignored")
		}
		if snapshot() != before {
			t.Fatal("failed writer left partial rows")
		}
		exec(`ALTER TABLE file_assets DROP CONSTRAINT reject_scan_test`)
	})
	t.Run("cancel-before-publish", func(t *testing.T) {
		before := snapshot()
		c, cancel := context.WithCancel(ctx)
		defer cancel()
		_, err := s.scanRemoteLibrary(c, "remote", "", func(map[string]any) error { cancel(); return c.Err() })
		if err == nil || snapshot() != before {
			t.Fatal("cancel published catalog")
		}
	})
	t.Run("stale-job-fence", func(t *testing.T) {
		exec(`INSERT INTO scan_jobs VALUES('job-stale','remote','interrupted',$1,NULL,'{}',NULL)`, playbackStamp(time.Now()))
		before := snapshot()
		if _, err := s.scanRemoteLibrary(ctx, "remote", "job-stale", nil); err == nil || snapshot() != before {
			t.Fatal("stale job published")
		}
	})
	t.Run("job-and-catalog-complete-atomic", func(t *testing.T) {
		exec(`INSERT INTO scan_jobs VALUES('job-live','remote','running',$1,NULL,'{}',NULL)`, playbackStamp(time.Now()))
		report, err := s.scanRemoteLibrary(ctx, "remote", "job-live", nil)
		if err != nil || report["updated"] != 1 {
			t.Fatal("real job scan failed")
		}
		var status string
		var progress json.RawMessage
		pool.QueryRow(ctx, `SELECT status,progress FROM scan_jobs WHERE id='job-live'`).Scan(&status, &progress)
		if status != "complete" || !strings.Contains(string(progress), `"status": "complete"`) && !strings.Contains(string(progress), `"status":"complete"`) {
			t.Fatal("catalog completed without durable job completion")
		}
	})
	t.Run("missing-and-restore", func(t *testing.T) {
		mu.Lock()
		saved := songs
		songs = []map[string]any{}
		mu.Unlock()
		resetRequests("ok")
		scan(map[string]int{"added": 0, "updated": 0, "unchanged": 0, "missing": 3})
		scan(map[string]int{"missing": 0})
		mu.Lock()
		songs = saved
		mu.Unlock()
		scan(map[string]int{"added": 0, "updated": 3, "unchanged": 0, "missing": 0})
		var id string
		pool.QueryRow(ctx, `SELECT id FROM file_assets WHERE relative_path='song-a'`).Scan(&id)
		if id != asset {
			t.Fatal("restoring missing track changed identity")
		}
	})
	t.Run("real-background-worker-completion", func(t *testing.T) {
		owner, err := newScanJobsRuntime(ctx, s, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		defer owner.close()
		job, err := owner.submit(ctx, "Bearer synthetic-scan-admin", "remote", true)
		if err != nil {
			t.Fatal(err)
		}
		owner.start()
		finished := scanJobsWaitTerminal(t, ctx, s, job.ID)
		if finished.Status != "complete" || finished.Error != nil || finished.Progress["unchanged"] != float64(3) {
			t.Fatalf("real remote worker result: %+v", finished)
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		libraries, err := standaloneLibraries(ctx, tx, principal{Libraries: []string{"remote"}}, false)
		if err != nil || len(libraries) != 1 || finished.FinishedAt == nil {
			t.Fatalf("read remote scan completion: %+v, %v", libraries, err)
		}
		success, ok := libraries[0]["last_successful_scan"].(*string)
		if !ok || success == nil || *success != *finished.FinishedAt {
			t.Fatal("actual remote completion was not recognized as a successful full scan")
		}
	})
	t.Run("disabled-source", func(t *testing.T) {
		exec(`UPDATE remote_sources SET enabled=false`)
		before := snapshot()
		resetRequests("ok")
		_, err := s.scanRemoteLibrary(ctx, "remote", "", nil)
		if err == nil || len(offsets) != 0 || snapshot() != before {
			t.Fatal("disabled source reached provider/writer")
		}
	})
	t.Run("registration-to-real-worker", func(t *testing.T) {
		owner, err := newScanJobsRuntime(ctx, s, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		defer owner.close()
		s.scans = owner
		defer func() { s.scans = nil }()
		resetRequests("ok")
		result, err := s.registerSourceRegistry(ctx, "Bearer synthetic-scan-admin", sourceRegistryInput{Name: "  Registered Source  ", URL: provider.URL + "/", Username: " synthetic-new-user ", Password: password, HasPassword: true, AllowHTTP: true})
		if err != nil {
			t.Fatal(err)
		}
		id := result["id"].(string)
		job := result["job"].(scanJobData)
		if job.Library != id || job.Status != "queued" {
			t.Fatal("registration did not persist queued job")
		}
		owner.start()
		finished := scanJobsWaitTerminal(t, ctx, s, job.ID)
		if finished.Status != "complete" || finished.Progress["added"] != float64(3) {
			t.Fatalf("registered source first scan: %+v", finished)
		}
		var count int
		var root, name string
		if err := pool.QueryRow(ctx, `SELECT l.name,l.root,count(a.id) FROM libraries l JOIN file_assets a ON a.library_id=l.id WHERE l.id=$1 GROUP BY l.name,l.root`, id).Scan(&name, &root, &count); err != nil || name != "Registered Source" || root != "navidrome:"+id || count != 3 {
			t.Fatal("registered source catalog/root missing")
		}
	})
	if pool.Stat().AcquiredConns() != 0 {
		t.Fatal(fmt.Sprint("leaked scan connection: ", pool.Stat().AcquiredConns()))
	}
}

func TestScanJobsSourceSettingsInterlock(t *testing.T) {
	ctx, s, f := scanJobsPostgresFixture(t)
	s.remote = newRemoteSourcesRuntime()
	defer s.remote.close()
	owner := scanJobsOwner(t, ctx, s, 0, false)
	ready, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/ping.view" {
			t.Error("unexpected provider path")
		}
		close(ready)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Write([]byte(`{"subsonic-response":{"status":"ok"}}`))
	}))
	defer provider.Close()
	sealed, err := sealSourceRegistryPassword(s.mediaSecret, f.LibraryID, "synthetic-password")
	if err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, s.pool, `UPDATE remote_sources SET url=$2,credential=$3 WHERE library_id=$1`, f.LibraryID, provider.URL, sealed)
	done := make(chan error, 1)
	go func() {
		_, err := s.updateSourceRegistry(ctx, "Bearer "+scanJobsRuntimeAdmin, f.LibraryID, sourceRegistryInput{Name: "Changed while verifying", Enabled: true})
		done <- err
	}()
	scanJobsWait(t, ready)
	job, err := owner.submit(ctx, "Bearer "+scanJobsRuntimeAdmin, f.LibraryID, true)
	if err != nil || job.Status != "queued" {
		t.Fatal("submission blocked by network verification")
	}
	unblock()
	select {
	case err := <-done:
		var failure *coreHTTPError
		if !errors.As(err, &failure) || failure.Status != 409 {
			t.Fatalf("late queued job not fenced: %T", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("settings interlock blocked")
	}
	var name string
	var generation int
	if err := s.pool.QueryRow(ctx, `SELECT l.name,r.generation FROM libraries l JOIN remote_sources r ON r.library_id=l.id WHERE l.id=$1`, f.LibraryID).Scan(&name, &generation); err != nil || name != "Synthetic" || generation != 1 {
		t.Fatal("queued scan overwrote source settings")
	}
	_, err = s.updateSourceRegistry(ctx, "Bearer "+scanJobsRuntimeAdmin, f.LibraryID, sourceRegistryInput{Name: "Rejected before provider", Enabled: true})
	var failure *coreHTTPError
	if !errors.As(err, &failure) || failure.Status != 409 {
		t.Fatal("active scan must reject new settings before provider request")
	}
}
