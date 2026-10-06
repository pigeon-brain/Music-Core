package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const artistResolveAdmin = "Bearer synthetic-source-playlist-admin-token"

func artistResolveFixture(t *testing.T) (context.Context, *server, []string, string, map[string]any) {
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
	scanJobsSQL(t, ctx, pool, `DELETE FROM remote_assets`)
	scanJobsSQL(t, ctx, pool, `DELETE FROM remote_sources`)
	var fixture struct {
		Cases []struct {
			Assets    []any
			Responses []struct {
				Entity, ID, Query string
				Value             map[string]any
			}
		}
	}
	if e = tracksDecode(artistEnrichmentFixture, &fixture); e != nil {
		t.Fatal(e)
	}
	var release map[string]any
	for _, r := range fixture.Cases[0].Responses {
		if r.Entity == "release" && r.ID != "" {
			release = r.Value
			break
		}
	}
	if release == nil {
		t.Fatal("missing release fixture")
	}
	ids := []string{sourcePlaylistTestAsset}
	for i := 1; i < 4; i++ {
		ids = append(ids, fmt.Sprintf("00000000-0000-4000-8000-%012d", 250+i))
	}
	tx, e := pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	for i, id := range ids {
		tags := artistMap(scanArtistCopy(fixture.Cases[0].Assets[i]).(map[string]any)["tags"])
		tags["artist"] = []any{"Synthetic Soundtrack"}
		raw := map[string]any{"COMPOSER": []any{"Literal Composer & Guest/Guest"}}
		encoded, _ := json.Marshal(tags)
		rawEncoded, _ := json.Marshal(raw)
		if i == 0 {
			_, e = tx.Exec(ctx, `UPDATE file_assets SET tags=$2::json,raw_tags=$3::json WHERE id=$1`, id, string(encoded), string(rawEncoded))
		} else {
			_, e = tx.Exec(ctx, `INSERT INTO recordings(id) VALUES($1)`, id)
			if e != nil {
				t.Fatal(e)
			}
			_, e = tx.Exec(ctx, `INSERT INTO release_tracks(id,release_id,recording_id) VALUES($1,$2,$1)`, id, sourcePlaylistTestAsset)
			if e != nil {
				t.Fatal(e)
			}
			_, e = tx.Exec(ctx, `INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,tags,raw_tags,search_text,added_at) VALUES($1,$2,$1,$3,'1','1','synthetic','available',$4::json,$5::json,'synthetic','2000')`, id, sourcePlaylistTestLibrary, fmt.Sprintf("%d.flac", i), string(encoded), string(rawEncoded))
		}
		if e != nil {
			t.Fatal(e)
		}
		if e = scanIndexArtists(ctx, tx, id, sourcePlaylistTestLibrary, tags, raw); e != nil {
			t.Fatal(e)
		}
		if e = scanRefreshCatalog(ctx, tx, id, tags); e != nil {
			t.Fatal(e)
		}
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	return ctx, s, ids, scanArtistIdentity("Synthetic Soundtrack", nil), release
}
func artistResolveProvider(t *testing.T, s *server, release map[string]any, handler func(http.ResponseWriter, *http.Request) bool) *atomic.Int32 {
	t.Helper()
	var count atomic.Int32
	recordings := map[string]map[string]any{}
	for _, m := range artistArray(release["media"]) {
		for _, v := range artistArray(artistMap(m)["tracks"]) {
			rec := artistMap(artistMap(v)["recording"])
			recordings[artistString(rec["id"])] = rec
		}
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.Host != "musicbrainz.org" || r.Header.Get("Authorization") != "" {
			t.Error("public host/credential boundary violated")
		}
		if handler != nil && handler(w, r) {
			return
		}
		var value any
		switch {
		case r.URL.Path == "/ws/2/release":
			value = map[string]any{"count": 1, "releases": []any{map[string]any{"id": release["id"], "title": release["title"]}}}
		case r.URL.Path == "/ws/2/release/"+artistString(release["id"]):
			value = release
		case strings.HasPrefix(r.URL.Path, "/ws/2/recording/"):
			value = recordings[strings.TrimPrefix(r.URL.Path, "/ws/2/recording/")]
		case r.URL.Path == "/ws/2/recording":
			value = map[string]any{"count": 0, "recordings": []any{}}
		default:
			t.Errorf("unexpected metadata path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(value)
	}))
	t.Cleanup(provider.Close)
	artistInfoTestClient(s.artistMetadata, provider)
	transport := s.artistMetadata.client.Transport
	// The pure/HTTP fixture should not spend seconds sleeping per synthetic
	// reply. This reset runs under musicbrainz's mutex; a separate test below
	// checks the actual public rate limit without this adapter.
	s.artistMetadata.client.Transport = artistInfoTransport(func(r *http.Request) (*http.Response, error) {
		s.artistMetadata.last = time.Time{}
		return transport.RoundTrip(r)
	})
	return &count
}
func artistResolveSourceSnapshot(t *testing.T, ctx context.Context, s *server) string {
	t.Helper()
	var value string
	if e := s.pool.QueryRow(ctx, `SELECT json_agg(f ORDER BY id)::text FROM file_assets f`).Scan(&value); e != nil {
		t.Fatal(e)
	}
	return value
}
func TestArtistResolvePostgresHTTP(t *testing.T) {
	ctx, s, ids, artist, release := artistResolveFixture(t)
	calls := artistResolveProvider(t, s, release, nil)
	path := "/api/browse/artists/" + artist + "/resolve"
	reader := "Bearer " + sourcePlaylistTestReader
	source := artistResolveSourceSnapshot(t, ctx, s)
	if e := s.startPlaybackOwner(ctx, &playbackRuntime{}); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = s.playback.close() })
	sessionID := "00000000-0000-4000-8000-000000000499"
	session := artistEditHTTP(t, s, http.MethodPost, "/api/playback/sessions", artistResolveAdmin, map[string]any{"id": sessionID, "name": "Synthetic evidence queue"}, 201)
	session = artistEditHTTP(t, s, http.MethodPost, "/api/playback/sessions/"+sessionID+"/commands", artistResolveAdmin, map[string]any{"command_id": "00000000-0000-4000-8000-000000000498", "expected_version": session["version"], "action": "replace", "source": map[string]any{"asset_ids": []string{ids[0], ids[1], ids[0]}}, "play_when_ready": false}, 200)
	session = artistMap(session["session"])
	artistEditHTTP(t, s, http.MethodGet, "/api/browse/artists/"+artist, reader, nil, 200)
	if calls.Load() != 0 {
		t.Fatal("browse made public requests")
	}
	artistEditHTTP(t, s, http.MethodPost, path, reader, map[string]any{}, 403)
	preview := artistEditHTTP(t, s, http.MethodPost, path, artistResolveAdmin, map[string]any{}, 200)
	proposals := artistArray(preview["proposals"])
	if len(proposals) != 4 || artistString(preview["unresolved"]) != "0" {
		t.Fatal(preview)
	}
	if source != artistResolveSourceSnapshot(t, ctx, s) {
		t.Fatal("preview changed source rows")
	}
	result := artistEditHTTP(t, s, http.MethodPost, path+"/apply", artistResolveAdmin, map[string]any{"token": preview["token"]}, 200)
	if artistString(result["changed"]) != "4" {
		t.Fatal(result)
	}
	queue := artistEditHTTP(t, s, http.MethodGet, "/api/playback/sessions/"+sessionID, artistResolveAdmin, nil, 200)
	beforeEntries, afterEntries := artistArray(session["queue"]), artistArray(queue["queue"])
	if len(beforeEntries) != len(afterEntries) || artistPositive(queue["version"]) != artistPositive(session["version"])+1 || artistPositive(queue["queue_version"]) != artistPositive(session["queue_version"])+1 {
		t.Fatal("catalog notification missed its revision", queue)
	}
	for i, v := range beforeEntries {
		for _, key := range []string{"id", "asset_id", "origin"} {
			if !reflect.DeepEqual(artistMap(v)[key], artistMap(afterEntries[i])[key]) {
				t.Fatal("evidence reordered or replaced queue entries")
			}
		}
	}
	for _, key := range []string{"current_entry_id", "playback_id", "desired_state", "desired_position", "transport_revision", "seek_revision"} {
		if !reflect.DeepEqual(queue[key], session[key]) {
			t.Fatal("evidence changed transport", key)
		}
	}
	artistEditHTTP(t, s, http.MethodPost, path+"/apply", artistResolveAdmin, map[string]any{"token": preview["token"]}, 409)
	if source != artistResolveSourceSnapshot(t, ctx, s) {
		t.Fatal("evidence changed source rows")
	}
	fresh := newServer(s.pool, "synthetic-source-playlist-admin-token", nil)
	for i, id := range ids {
		value := artistEditHTTP(t, fresh, http.MethodGet, "/api/assets/"+id+"/artists", reader, nil, 200)
		if artistString(artistArray(value["artist"])[0]) != fmt.Sprintf("Performer %d", i+1) || len(artistArray(value["composer"])) != 1 || value["artist_evidence"] == nil {
			t.Fatal(value)
		}
		tx, e := s.pool.Begin(ctx)
		if e != nil {
			t.Fatal(e)
		}
		a, e := readArtistEditAsset(ctx, tx, principal{Libraries: []string{sourcePlaylistTestLibrary}}, id, false)
		if e != nil {
			t.Fatal(e)
		}
		if e = scanIndexArtists(ctx, tx, id, sourcePlaylistTestLibrary, a.Tags, a.Raw); e != nil {
			t.Fatal(e)
		}
		if e = tx.Commit(ctx); e != nil {
			t.Fatal(e)
		}
		again := artistEditHTTP(t, fresh, http.MethodGet, "/api/assets/"+id+"/artists", reader, nil, 200)
		if !reflect.DeepEqual(value, again) {
			t.Fatal("rescan rewrote preserved evidence")
		}
	}
	reset := artistEditHTTP(t, fresh, http.MethodDelete, "/api/assets/"+ids[0]+"/artist-evidence", artistResolveAdmin, map[string]any{"expected_version": 2}, 200)
	if reset["artist_evidence"] != nil || artistArray(reset["artist"])[0] != "Synthetic Soundtrack" {
		t.Fatal(reset)
	}
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET tags=jsonb_set(tags::jsonb,'{title}','"Changed source title"')::json WHERE id=$1`, ids[1])
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	a, e := readArtistEditAsset(ctx, tx, principal{Libraries: []string{sourcePlaylistTestLibrary}}, ids[1], false)
	if e != nil {
		t.Fatal(e)
	}
	if e = scanIndexArtists(ctx, tx, a.ID, a.Library, a.Tags, a.Raw); e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	changed := artistEditHTTP(t, fresh, http.MethodGet, "/api/assets/"+ids[1]+"/artists", reader, nil, 200)
	if changed["artist_evidence"] != nil || artistArray(changed["artist"])[0] != "Synthetic Soundtrack" {
		t.Fatal(changed)
	}
}
func TestArtistResolvePostgresAtomic(t *testing.T) {
	t.Run("stale manual and retry priority", func(t *testing.T) {
		ctx, s, ids, artist, release := artistResolveFixture(t)
		artistResolveProvider(t, s, release, nil)
		path := "/api/browse/artists/" + artist + "/resolve"
		preview := artistEditHTTP(t, s, http.MethodPost, path, artistResolveAdmin, map[string]any{}, 200)
		artistEditHTTP(t, s, http.MethodPut, "/api/assets/"+ids[1]+"/artists", artistResolveAdmin, map[string]any{"expected_version": 1, "credits": []any{map[string]any{"name": "Synthetic Soundtrack", "role": "primary"}}}, 200)
		artistEditHTTP(t, s, http.MethodPost, path+"/apply", artistResolveAdmin, map[string]any{"token": preview["token"]}, 409)
		var count int
		if e := s.pool.QueryRow(ctx, `SELECT count(*) FROM artist_indexes WHERE file_credits->'evidence' IS NOT NULL`).Scan(&count); e != nil || count != 0 {
			t.Fatal("stale apply partially wrote", count, e)
		}
		preview = artistEditHTTP(t, s, http.MethodPost, path, artistResolveAdmin, map[string]any{}, 200)
		if len(artistArray(preview["proposals"])) != 3 {
			t.Fatal("manual override proposed", preview)
		}
		result := artistEditHTTP(t, s, http.MethodPost, path+"/apply", artistResolveAdmin, map[string]any{"token": preview["token"]}, 200)
		if artistString(result["changed"]) != "3" {
			t.Fatal(result)
		}
		manual := artistEditHTTP(t, s, http.MethodGet, "/api/assets/"+ids[1]+"/artists", artistResolveAdmin, nil, 200)
		if manual["manual"] != true || artistArray(manual["artist"])[0] != "Synthetic Soundtrack" {
			t.Fatal(manual)
		}
	})
	t.Run("second row failure rolls back all and token retries", func(t *testing.T) {
		ctx, s, ids, artist, release := artistResolveFixture(t)
		artistResolveProvider(t, s, release, nil)
		path := "/api/browse/artists/" + artist + "/resolve"
		preview := artistEditHTTP(t, s, http.MethodPost, path, artistResolveAdmin, map[string]any{}, 200)
		scanJobsSQL(t, ctx, s.pool, `CREATE FUNCTION synthetic_evidence_failure() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.asset_id='`+ids[1]+`' THEN RAISE EXCEPTION 'synthetic'; END IF; RETURN NEW; END $$`)
		scanJobsSQL(t, ctx, s.pool, `CREATE TRIGGER synthetic_evidence_failure BEFORE UPDATE ON artist_indexes FOR EACH ROW EXECUTE FUNCTION synthetic_evidence_failure()`)
		artistEditHTTP(t, s, http.MethodPost, path+"/apply", artistResolveAdmin, map[string]any{"token": preview["token"]}, 503)
		var versions int
		if e := s.pool.QueryRow(ctx, `SELECT sum(version) FROM artist_indexes`).Scan(&versions); e != nil || versions != 4 {
			t.Fatal("partial transaction survived", versions, e)
		}
		scanJobsSQL(t, ctx, s.pool, `DROP TRIGGER synthetic_evidence_failure ON artist_indexes`)
		result := artistEditHTTP(t, s, http.MethodPost, path+"/apply", artistResolveAdmin, map[string]any{"token": preview["token"]}, 200)
		if artistString(result["changed"]) != "4" {
			t.Fatal(result)
		}
	})
	t.Run("two actual HTTP applies commit once", func(t *testing.T) {
		_, s, _, artist, release := artistResolveFixture(t)
		artistResolveProvider(t, s, release, nil)
		path := "/api/browse/artists/" + artist + "/resolve"
		preview := artistEditHTTP(t, s, http.MethodPost, path, artistResolveAdmin, map[string]any{}, 200)
		listener := httptest.NewServer(s)
		defer listener.Close()
		body, _ := json.Marshal(map[string]any{"token": preview["token"]})
		statuses := make(chan int, 2)
		var wait sync.WaitGroup
		for i := 0; i < 2; i++ {
			wait.Add(1)
			go func() {
				defer wait.Done()
				req, _ := http.NewRequest(http.MethodPost, listener.URL+path+"/apply", strings.NewReader(string(body)))
				req.Header.Set("Authorization", artistResolveAdmin)
				response, e := listener.Client().Do(req)
				if e != nil {
					t.Error(e)
					statuses <- 0
					return
				}
				response.Body.Close()
				statuses <- response.StatusCode
			}()
		}
		wait.Wait()
		a, b := <-statuses, <-statuses
		if !(a == 200 && b == 409 || b == 200 && a == 409) {
			t.Fatal(a, b)
		}
	})
}
func TestArtistResolvePostgresPublicFences(t *testing.T) {
	t.Run("public failure changes nothing and expiry is process local", func(t *testing.T) {
		ctx, s, _, artist, release := artistResolveFixture(t)
		artistResolveProvider(t, s, release, func(w http.ResponseWriter, r *http.Request) bool { w.WriteHeader(502); return true })
		path := "/api/browse/artists/" + artist + "/resolve"
		before := artistResolveSourceSnapshot(t, ctx, s)
		preview := artistEditHTTP(t, s, http.MethodPost, path, artistResolveAdmin, map[string]any{}, 200)
		if len(artistArray(preview["proposals"])) != 0 || artistString(preview["unresolved"]) != "4" {
			t.Fatal(preview)
		}
		s.artistMetadata.previews.mu.Lock()
		entry := s.artistMetadata.previews.entries[artistString(preview["token"])]
		entry.at = time.Now().Add(-16 * time.Minute)
		s.artistMetadata.previews.entries[artistString(preview["token"])] = entry
		s.artistMetadata.previews.mu.Unlock()
		artistEditHTTP(t, s, http.MethodPost, path+"/apply", artistResolveAdmin, map[string]any{"token": preview["token"]}, 409)
		if before != artistResolveSourceSnapshot(t, ctx, s) {
			t.Fatal("public failure changed file rows")
		}
	})
	t.Run("single DB lease free during public call and late unavailable denied", func(t *testing.T) {
		ctx, s, _, artist, release := artistResolveFixture(t)
		cfg := s.pool.Config().Copy()
		cfg.MaxConns = 1
		small, e := pgxpool.NewWithConfig(ctx, cfg)
		if e != nil {
			t.Fatal(e)
		}
		defer small.Close()
		s.pool = small
		entered, releaseCall := make(chan struct{}), make(chan struct{})
		var once sync.Once
		artistResolveProvider(t, s, release, func(w http.ResponseWriter, r *http.Request) bool {
			once.Do(func() { close(entered); <-releaseCall })
			return false
		})
		done := make(chan error, 1)
		go func() { _, e := s.artistResolvePreview(ctx, artistResolveAdmin, artist, ""); done <- e }()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("public lookup did not start")
		}
		mutation, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		_, e = small.Exec(mutation, `UPDATE libraries SET status='unavailable' WHERE id=$1`, sourcePlaylistTestLibrary)
		cancel()
		close(releaseCall)
		if e != nil {
			t.Fatal("DB lease held during network", e)
		}
		if e = <-done; coreStatus(e) != 404 {
			t.Fatal("late unavailable artist exposed", e)
		}
	})
}

func TestArtistResolvePostgresSelectedRelease(t *testing.T) {
	ctx, s, _, artist, release := artistResolveFixture(t)
	release["title"] = "Synthetic original release"
	for _, m := range artistArray(release["media"]) {
		for i, v := range artistArray(artistMap(m)["tracks"]) {
			track := artistMap(v)
			track["title"] = fmt.Sprintf("Original language %d", i)
			artistMap(track["recording"])["title"] = track["title"]
		}
	}
	artistResolveProvider(t, s, release, nil)
	path := "/api/browse/artists/" + artist + "/resolve"
	before := artistResolveSourceSnapshot(t, ctx, s)
	preview := artistEditHTTP(t, s, http.MethodPost, path, artistResolveAdmin, map[string]any{"release_id": release["id"]}, 200)
	if len(artistArray(preview["proposals"])) != 4 {
		t.Fatal(preview)
	}
	for _, v := range artistArray(preview["proposals"]) {
		p := artistMap(v)
		if artistMap(p["evidence"])["title_matches"] != false || artistMap(p["evidence"])["album_matches"] != false {
			t.Fatal("review evidence hid translated title differences", p)
		}
	}
	artistEditHTTP(t, s, http.MethodPost, path+"/apply", artistResolveAdmin, map[string]any{"token": preview["token"]}, 200)
	if before != artistResolveSourceSnapshot(t, ctx, s) {
		t.Fatal("explicit edition rewrote original title or positions")
	}
	artistEditHTTP(t, s, http.MethodPost, path+"/apply", "", map[string]any{"token": "expired-token-xxxxxxxxxxxxxx"}, 401)
	artistEditHTTP(t, s, http.MethodPost, path+"/apply", "Bearer "+sourcePlaylistTestReader, map[string]any{"token": "expired-token-xxxxxxxxxxxxxx"}, 403)
	artistEditHTTP(t, s, http.MethodPost, path, artistResolveAdmin, map[string]any{"release_id": "invalid"}, 422)
}

func TestArtistEvidencePreviewCacheBounds(t *testing.T) {
	var cache artistPreviewCache
	for i := 0; i < 10; i++ {
		cache.save(fmt.Sprint(i), artistEvidencePreview{at: time.Now(), bytes: 1})
	}
	if _, ok := cache.load("0"); ok {
		t.Fatal("count eviction failed")
	}
	cache.save("large", artistEvidencePreview{at: time.Now(), bytes: artistPreviewBytes})
	if len(cache.entries) != 1 || cache.bytes != artistPreviewBytes {
		t.Fatal("total byte budget failed")
	}
	cache.consume("large")
	if cache.bytes != 0 || len(cache.entries) != 0 {
		t.Fatal("consumption leaked cache")
	}
}
func TestArtistEvidencePublicReadContracts(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"count": 0, "recordings": []any{}})
	}))
	defer provider.Close()
	m := newArtistMetadataRuntime()
	artistInfoTestClient(m, provider)
	fetch := m.evidenceFetch(context.Background())
	start := time.Now()
	if _, e := fetch("recording", "", `recording:"Synthetic"`); e != nil {
		t.Fatal(e)
	}
	if _, e := fetch("recording", "", `recording:"Synthetic"`); e != nil {
		t.Fatal(e)
	}
	if calls.Load() != 1 {
		t.Fatal("cache did not bound repeated lookup")
	}
	if _, e := fetch("recording", "", `recording:"Other"`); e != nil {
		t.Fatal(e)
	}
	if time.Since(start) < time.Second {
		t.Fatal("public rate limit missing")
	}
	if _, e := fetch("release", "00000000-0000-4000-8000-000000000123", ""); e == nil {
		t.Fatal("mismatched entity identity accepted")
	}
}
