//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanAlbumMergeKeepsRedirectAndPreferencesPostgres(t *testing.T) {
	ctx, s, other, _ := artistEditFixture(t)
	const target = sourcePlaylistTestAsset
	const source = "00000000-0000-4000-8000-000000000189"
	root := t.TempDir()
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET root=$1,root_identity=$2 WHERE id=$3`, root, originalTestIdentity(t, root), sourcePlaylistTestLibrary)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,'other-group','Synthetic')`, source, sourcePlaylistTestLibrary)
	scanJobsSQL(t, ctx, s.pool, `UPDATE release_tracks SET release_id=$1 WHERE id=$2`, source, other)
	for _, item := range []struct{ id, name string }{{target, "01.flac"}, {other, "zz-02.flac"}} {
		file := filepath.Join(root, item.name)
		if err := os.WriteFile(file, []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		size, mtime := scanLocalStat(info)
		scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET relative_path=$1,size=$2,mtime_ns=$3 WHERE id=$4`, item.name, size, mtime, item.id)
	}
	// Unavailable paths fill the first page between two real album tracks.
	// The later track still has to merge into the same album.
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO file_assets
 (id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,tags,raw_tags,search_text,added_at)
 SELECT 'album-page-'||n,$1,$2,'middle-'||n||'.flac','1','1','synthetic','available','{}','{}','','2000'
 FROM generate_series(1,255) n`, sourcePlaylistTestLibrary, target)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO album_user_state(user_id,release_id,"values",version)
 VALUES('synthetic-user',$1,'{"favorite":true}',1)`, source)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	result, err := scanReconcileAlbums(ctx, tx, sourcePlaylistTestLibrary)
	if err != nil || result["merged"] != 1 || result["deferred"] != 255 {
		t.Fatalf("album merge: %v, %v", result, err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var redirect, album string
	var favorite bool
	if err = s.pool.QueryRow(ctx, `SELECT
  (SELECT target_id FROM release_redirects WHERE source_id=$1),
  (SELECT release_id FROM release_tracks WHERE id=$2),
  (SELECT ("values"->>'favorite')::boolean FROM album_user_state WHERE release_id=$3 AND user_id='synthetic-user')`,
		source, other, target).Scan(&redirect, &album, &favorite); err != nil || redirect != target || album != target || !favorite {
		t.Fatalf("redirect, track and favorite must survive album merge: %v", err)
	}
}
