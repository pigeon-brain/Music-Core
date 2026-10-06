package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const sourcePlaylistTestLibrary = "00000000-0000-4000-8000-000000000101"
const sourcePlaylistTestAsset = "00000000-0000-4000-8000-000000000102"
const sourcePlaylistTestPlaylist = "00000000-0000-4000-8000-000000000103"
const sourcePlaylistTestOperation = "00000000-0000-4000-8000-000000000104"
const sourcePlaylistTestReader = "synthetic-source-playlist-reader-token"

type sourcePlaylistTestProvider struct {
	mu               sync.Mutex
	entryCount       int
	entered, release chan struct{}
	gate             bool
}

func (p *sourcePlaylistTestProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.ParseForm() != nil || r.FormValue("u") != "synthetic-user" {
		http.Error(w, "synthetic request rejected", 400)
		return
	}
	p.mu.Lock()
	n, gate, entered, release := p.entryCount, p.gate, p.entered, p.release
	p.gate = false
	p.mu.Unlock()
	if gate {
		close(entered)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
	}
	entries := []any{}
	for i := 0; i < n; i++ {
		entries = append(entries, map[string]any{"id": "synthetic-song", "title": "Synthetic song"})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"subsonic-response": map[string]any{"status": "ok", "version": "1.16.1", "playlist": map[string]any{"id": "synthetic-list", "name": "합성 🎵", "songCount": n, "entry": entries}}})
}
func (p *sourcePlaylistTestProvider) block(t *testing.T) (<-chan struct{}, func()) {
	t.Helper()
	p.mu.Lock()
	p.entered, p.release = make(chan struct{}), make(chan struct{})
	p.gate = true
	entered, release := p.entered, p.release
	p.mu.Unlock()
	var once sync.Once
	done := func() { once.Do(func() { close(release) }) }
	t.Cleanup(done)
	return entered, done
}
func sourcePlaylistPostgresFixture(t *testing.T) (context.Context, *server, *sourcePlaylistTestProvider) {
	t.Helper()
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	provider := &sourcePlaylistTestProvider{entryCount: 1}
	upstream := httptest.NewServer(provider)
	t.Cleanup(upstream.Close)
	config := pool.Config().Copy()
	config.MaxConns = 1
	small, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(small.Close)
	s := newServer(small, "synthetic-source-playlist-admin-token", nil)
	s.remote = newRemoteSourcesRuntime()
	t.Cleanup(s.remote.close)
	credential, err := sealSourceRegistryPassword(s.mediaSecret, sourcePlaylistTestLibrary, "synthetic-provider-password")
	if err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report,catalog_revision) VALUES($1,'Synthetic','synthetic:','synthetic','complete','{}',1)`, sourcePlaylistTestLibrary)
	scanJobsSQL(t, ctx, pool, `INSERT INTO remote_sources(library_id,kind,url,username,credential,enabled,generation) VALUES($1,'navidrome',$2,'synthetic-user',$3,true,1)`, sourcePlaylistTestLibrary, upstream.URL, credential)
	scanJobsSQL(t, ctx, pool, `INSERT INTO recordings(id) VALUES($1);`, sourcePlaylistTestAsset)
	scanJobsSQL(t, ctx, pool, `INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,'synthetic','Synthetic')`, sourcePlaylistTestAsset, sourcePlaylistTestLibrary)
	scanJobsSQL(t, ctx, pool, `INSERT INTO release_tracks(id,release_id,recording_id) VALUES($1,$1,$1)`, sourcePlaylistTestAsset)
	scanJobsSQL(t, ctx, pool, `INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,tags,raw_tags,search_text,added_at) VALUES($1,$2,$1,'synthetic', '1','1','synthetic','available','{}','{}','synthetic','2000')`, sourcePlaylistTestAsset, sourcePlaylistTestLibrary)
	scanJobsSQL(t, ctx, pool, `INSERT INTO remote_assets(asset_id,source_id,external_id,revision) VALUES($1,$2,'synthetic-song','synthetic')`, sourcePlaylistTestAsset, sourcePlaylistTestLibrary)
	hash := sha256.Sum256([]byte(sourcePlaylistTestReader))
	grants, _ := json.Marshal([]string{sourcePlaylistTestLibrary})
	scanJobsSQL(t, ctx, pool, `INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked) VALUES($1,'synthetic-reader',$2,$3,false)`, sourcePlaylistTestOperation, hex.EncodeToString(hash[:]), grants)
	return ctx, s, provider
}
func sourcePlaylistTestInput() sourcePlaylistInput {
	return sourcePlaylistInput{Source: sourcePlaylistTestLibrary, External: "synthetic-list", Username: "synthetic-user", Password: "synthetic-provider-password", Playlist: sourcePlaylistTestPlaylist, Operation: sourcePlaylistTestOperation, Name: "Synthetic", Version: 0}
}
func sourcePlaylistTestAttach(t *testing.T, ctx context.Context, s *server, in sourcePlaylistInput) {
	t.Helper()
	value, err := s.sourcePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, in, "preview")
	if err != nil {
		t.Fatal(err)
	}
	in.Revision = value.(sourcePlaylistPreview).Revision
	if _, err = s.sourcePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, in, "copy"); err != nil {
		t.Fatal(err)
	}
	in.Version = 1
	if _, err = s.sourcePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, in, "attach"); err != nil {
		t.Fatal(err)
	}
}
func TestSourcePlaylistsPostgresFences(t *testing.T) {
	t.Run("no DB lease during provider and late revoked token", func(t *testing.T) {
		ctx, s, provider := sourcePlaylistPostgresFixture(t)
		in := sourcePlaylistTestInput()
		value, err := s.sourcePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, in, "preview")
		if err != nil {
			t.Fatal(err)
		}
		in.Revision = value.(sourcePlaylistPreview).Revision
		entered, release := provider.block(t)
		done := make(chan error, 1)
		go func() {
			_, e := s.sourcePlaylistRequest(ctx, "Bearer "+sourcePlaylistTestReader, in, "copy")
			done <- e
		}()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("provider did not start")
		}
		mutation, stop := context.WithTimeout(ctx, 500*time.Millisecond)
		_, err = s.pool.Exec(mutation, `UPDATE api_tokens SET revoked=true`)
		stop()
		if err != nil {
			release()
			t.Fatal("provider held the single DB lease", err)
		}
		release()
		if err = <-done; !errors.Is(err, errUnauthorized) {
			t.Fatal("revoked actor was accepted", err)
		}
		var count int
		if err = s.pool.QueryRow(ctx, `SELECT count(*) FROM playlists`).Scan(&count); err != nil || count != 0 {
			t.Fatal("revoked copy wrote a playlist", err)
		}
	})
	t.Run("local edit during remote fetch preserves target", func(t *testing.T) {
		ctx, s, provider := sourcePlaylistPostgresFixture(t)
		sourcePlaylistTestAttach(t, ctx, s, sourcePlaylistTestInput())
		provider.mu.Lock()
		provider.entryCount = 2
		provider.mu.Unlock()
		entered, release := provider.block(t)
		done := make(chan any, 1)
		go func() {
			value, e := s.refreshSourcePlaylist(ctx, sourcePlaylistTestPlaylist, false, "")
			if e != nil {
				done <- e
			} else {
				done <- value
			}
		}()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("refresh did not fetch")
		}
		scanJobsSQL(t, ctx, s.pool, `UPDATE playlists SET entries='[]',version=2 WHERE id=$1`, sourcePlaylistTestPlaylist)
		release()
		value := <-done
		link, ok := value.(*sourcePlaylistLink)
		if !ok || link.Status != "conflict" {
			t.Fatal("concurrent local edit was overwritten", value)
		}
		var raw []byte
		if err := s.pool.QueryRow(ctx, `SELECT entries FROM playlists WHERE id=$1`, sourcePlaylistTestPlaylist).Scan(&raw); err != nil || string(raw) != "[]" {
			t.Fatal("local edit changed", err)
		}
	})
	t.Run("automatic due selection and disable fence", func(t *testing.T) {
		ctx, s, provider := sourcePlaylistPostgresFixture(t)
		sourcePlaylistTestAttach(t, ctx, s, sourcePlaylistTestInput())
		scanJobsSQL(t, ctx, s.pool, `UPDATE source_playlist_links SET checked_at=NULL`)
		provider.mu.Lock()
		provider.entryCount = 2
		provider.mu.Unlock()
		id, err := s.runDueSourcePlaylist(ctx, time.Hour)
		if err != nil || id != sourcePlaylistTestPlaylist {
			t.Fatal("due owner did not refresh", id, err)
		}
		var version int64
		if err = s.pool.QueryRow(ctx, `SELECT version FROM playlists WHERE id=$1`, id).Scan(&version); err != nil || version != 2 {
			t.Fatal("due update did not publish", version, err)
		}
		scanJobsSQL(t, ctx, s.pool, `UPDATE source_playlist_links SET checked_at=NULL,auto_enabled=false`)
		id, err = s.runDueSourcePlaylist(ctx, time.Hour)
		if err != nil || id != "" {
			t.Fatal("disabled link remained due", id, err)
		}
		scanJobsSQL(t, ctx, s.pool, `UPDATE source_playlist_links SET auto_enabled=true`)
		entered, release := provider.block(t)
		done := make(chan error, 1)
		go func() { _, e := s.refreshSourcePlaylist(ctx, sourcePlaylistTestPlaylist, true, ""); done <- e }()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("automatic request did not start")
		}
		scanJobsSQL(t, ctx, s.pool, `UPDATE source_playlist_links SET auto_enabled=false`)
		release()
		if err = <-done; err != nil {
			t.Fatal(err)
		}
		if err = s.pool.QueryRow(ctx, `SELECT version FROM playlists WHERE id=$1`, sourcePlaylistTestPlaylist).Scan(&version); err != nil || version != 2 {
			t.Fatal("disable during fetch changed target", err)
		}
	})
	t.Run("credential binds playlist source and username", func(t *testing.T) {
		_, s, _ := sourcePlaylistPostgresFixture(t)
		value, err := s.sealSourcePlaylistPassword(sourcePlaylistTestPlaylist, sourcePlaylistTestLibrary, "synthetic-user", "synthetic-password")
		if err != nil {
			t.Fatal(err)
		}
		row := &sourcePlaylistLink{Playlist: sourcePlaylistTestPlaylist, Source: sourcePlaylistTestLibrary, Username: "synthetic-user", Credential: value}
		password, err := s.openSourcePlaylistPassword(row)
		if err != nil || password != "synthetic-password" {
			t.Fatal("sealed credential failed", err)
		}
		row.Playlist = sourcePlaylistTestOperation
		if _, err = s.openSourcePlaylistPassword(row); err == nil {
			t.Fatal("credential transplant was accepted")
		}
	})
	t.Run("source generation and lost grants fence remote publication", func(t *testing.T) {
		ctx, s, provider := sourcePlaylistPostgresFixture(t)
		sourcePlaylistTestAttach(t, ctx, s, sourcePlaylistTestInput())
		provider.mu.Lock()
		provider.entryCount = 2
		provider.mu.Unlock()
		entered, release := provider.block(t)
		done := make(chan error, 1)
		go func() { _, e := s.refreshSourcePlaylist(ctx, sourcePlaylistTestPlaylist, true, ""); done <- e }()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("refresh did not fetch")
		}
		scanJobsSQL(t, ctx, s.pool, `UPDATE remote_sources SET generation=generation+1`)
		release()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		var version int64
		if err := s.pool.QueryRow(ctx, `SELECT version FROM playlists WHERE id=$1`, sourcePlaylistTestPlaylist).Scan(&version); err != nil || version != 1 {
			t.Fatal("stale generation changed target", version, err)
		}
		scanJobsSQL(t, ctx, s.pool, `UPDATE api_tokens SET library_ids='[]'`)
		value, err := s.refreshSourcePlaylist(ctx, sourcePlaylistTestPlaylist, true, "")
		if err != nil || value.(*sourcePlaylistLink).Status != "permission" {
			t.Fatal("lost library grant was accepted", value, err)
		}
		if err := s.pool.QueryRow(ctx, `SELECT version FROM playlists WHERE id=$1`, sourcePlaylistTestPlaylist).Scan(&version); err != nil || version != 1 {
			t.Fatal("lost grant changed target", version, err)
		}
	})
	t.Run("owner cancellation interrupts provider request", func(t *testing.T) {
		ctx, s, provider := sourcePlaylistPostgresFixture(t)
		sourcePlaylistTestAttach(t, ctx, s, sourcePlaylistTestInput())
		entered, release := provider.block(t)
		defer release()
		owner, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() { _, e := s.refreshSourcePlaylist(owner, sourcePlaylistTestPlaylist, true, ""); done <- e }()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("refresh did not fetch")
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatal("provider ignored owner cancellation", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("owner shutdown remained blocked")
		}
	})
}
