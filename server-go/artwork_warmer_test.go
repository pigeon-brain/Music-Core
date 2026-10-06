package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestArtworkWarmerForegroundAndCancellation(t *testing.T) {
	r := newArtworkWarmer(context.Background(), nil, true, 8)
	for i := 0; i < 300; i++ {
		r.submit(string(rune(i + 1)))
	}
	r.submit(string(rune(1)))
	if r.status()["pending_libraries"] != 256 || r.workers != 2 {
		t.Fatal("queue/concurrency is unbounded")
	}
	r.mu.Lock()
	r.pending = nil
	r.mu.Unlock()
	var started atomic.Int32
	r.covers = func(context.Context, string) ([]string, error) { return []string{"one", "two", "three"}, nil }
	r.warm = func(ctx context.Context, _ string) error { started.Add(1); <-ctx.Done(); return ctx.Err() }
	r.foreground()
	r.start()
	select {
	case <-time.After(30 * time.Millisecond):
	}
	if started.Load() != 0 {
		t.Fatal("precache ignored browsing")
	}
	done := make(chan struct{})
	go func() { r.close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("idle wait did not cancel")
	}
	if started.Load() != 0 {
		t.Fatal("cancelled scheduler began I/O")
	}
	// Active batches also must finish before the artwork cache can close.
	r = newArtworkWarmer(context.Background(), nil, true, 2)
	r.covers = func(context.Context, string) ([]string, error) { return []string{"one", "two", "three"}, nil }
	entered := make(chan struct{}, 2)
	r.warm = func(ctx context.Context, _ string) error { entered <- struct{}{}; <-ctx.Done(); return ctx.Err() }
	r.start()
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("batch did not start")
		}
	}
	r.close()
	select {
	case <-entered:
		t.Fatal("started another batch after cancellation")
	default:
	}
}

func TestArtworkWarmerPostgresCacheAndLease(t *testing.T) {
	ctx, s, _ := sourcePlaylistPostgresFixture(t)
	r := newArtworkWarmer(ctx, s, true, 4)
	defer r.close()
	ids, e := r.coverIDs(ctx, "")
	if e != nil || len(ids) != 0 {
		t.Fatal("remote library entered warmer", ids, e)
	}
	asset, dir := artworkLocalFixture(t, false, []byte("fLaC\x80\x00\x00\x00"))
	artworkLocalWrite(t, filepath.Join(dir, "cover.png"), artworkLocalPNG(t, 60))
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_assets`)
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_sources`)
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET root=$2,root_identity=$3 WHERE id=$1`, sourcePlaylistTestLibrary, asset.Root, asset.Identity)
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET relative_path=$2,size=$3,mtime_ns=$4,content_hash=$5,tags='{"has_embedded_art":true}' WHERE id=$1`, sourcePlaylistTestAsset, asset.Relative, asset.Size, asset.Mtime, asset.Revision)
	// Prefer the embedded-art candidate, exclude duplicate catalog entries.
	second := "00000000-0000-4000-8000-000000000099"
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,tags,raw_tags,search_text,added_at) SELECT $1,library_id,release_track_id,'other','1','1','other','available','{}','{}','other','2001' FROM file_assets WHERE id=$2`, second, sourcePlaylistTestAsset)
	ids, e = r.coverIDs(ctx, sourcePlaylistTestLibrary)
	if e != nil || !reflect.DeepEqual(ids, []string{sourcePlaylistTestAsset}) {
		t.Fatal("wrong cover representative", ids, e)
	}
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET catalog_duplicate=true WHERE id=$1`, sourcePlaylistTestAsset)
	ids, e = r.coverIDs(ctx, "")
	if e != nil || !reflect.DeepEqual(ids, []string{second}) {
		t.Fatal("duplicate was warmed", ids, e)
	}
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET catalog_duplicate=false WHERE id=$1`, sourcePlaylistTestAsset)
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET status='missing' WHERE id=$1`, second)
	binary, _ := transcodeRemoteTools(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var renders atomic.Int32
	s.artwork = newArtworkRuntime(t.TempDir(), 16<<20, func(ctx context.Context, data []byte, size int) ([]byte, string, error) {
		if renders.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
		return artworkResizeWithBinary(ctx, binary, data, size)
	})
	defer s.artwork.close()
	done := make(chan error, 1)
	go func() { done <- r.warmAsset(ctx, sourcePlaylistTestAsset) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("real cover did not reach renderer")
	}
	probe, stop := context.WithTimeout(ctx, 500*time.Millisecond)
	_, e = s.pool.Exec(probe, `UPDATE libraries SET catalog_revision=catalog_revision+1`)
	stop()
	close(release)
	if e != nil {
		t.Fatal("renderer retained sole DB lease", e)
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	art, _, e := s.artworkDocument(ctx, "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestAsset, "", false, 384)
	if e != nil || len(art.data) == 0 || art.mime != "image/webp" || renders.Load() != 1 {
		t.Fatal("foreground did not reuse warm cache", e, art.mime, renders.Load())
	}
	// Permission and source checks still precede cache hits.
	scanJobsSQL(t, ctx, s.pool, `UPDATE api_tokens SET revoked=true`)
	if _, _, e = s.artworkDocument(ctx, "Bearer "+sourcePlaylistTestReader, sourcePlaylistTestAsset, "", false, 384); !errors.Is(e, errUnauthorized) {
		t.Fatal("warm cache bypassed revoked token", e)
	}
	if e = os.Remove(filepath.Join(asset.Root, asset.Relative)); e != nil {
		t.Fatal(e)
	}
	if e = r.warmAsset(ctx, sourcePlaylistTestAsset); e == nil {
		t.Fatal("deleted original passed checked cache load")
	}
	// Standalone middleware reports a real owner and postpones on browse requests.
	s.warmer = r
	s.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/browse/artists", nil))
	r.mu.Lock()
	future := time.Until(r.foregroundUntil) > time.Second
	r.mu.Unlock()
	if !future {
		t.Fatal("foreground HTTP did not postpone warmer")
	}
}
