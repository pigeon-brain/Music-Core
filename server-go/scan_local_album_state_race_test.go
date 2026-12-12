//go:build linux || windows

package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLocalScanProtectsAlbumStateCommittedWhileWaitingForLibrary(t *testing.T) {
	worker := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if worker == "" {
		t.Skip("requires the actual built Go CLI worker")
	}
	t.Run("favorite", func(t *testing.T) { testLocalScanConcurrentAlbumState(t, worker, false) })
	t.Run("cover", func(t *testing.T) { testLocalScanConcurrentAlbumState(t, worker, true) })
}

func testLocalScanConcurrentAlbumState(t *testing.T, worker string, cover bool) {
	t.Helper()
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	const library = "00000000-0000-4000-8000-000000000230"
	s := newServer(pool, "synthetic-album-state-race-admin", nil)
	s.metadata = newScanLocalMetadataRuntime(ctx, worker)
	t.Cleanup(s.metadata.close)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
VALUES($1,'Synthetic',$2,$3,'not_scanned','{}')`, library, directory, root.identity)
	path := filepath.Join(directory, "track.wav")
	writeAlbumTitle := func(title string) {
		t.Helper()
		transcodeWriteWAV(t, path)
		wav, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		tag := scanID3TestTag(4, 0, scanID3TestFrame(4, "TALB", 0, []byte("\x03"+title)))
		wav = append(wav, "id3 "...)
		wav = binary.LittleEndian.AppendUint32(wav, uint32(len(tag)))
		wav = append(wav, tag...)
		if len(tag)%2 != 0 {
			wav = append(wav, 0)
		}
		binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
		if err = os.WriteFile(path, wav, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeAlbumTitle("Synthetic Original")
	if _, err := s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil); err != nil {
		t.Fatal(err)
	}
	currentRelease := func() string {
		t.Helper()
		var release string
		err := pool.QueryRow(ctx, `SELECT t.release_id FROM file_assets f
JOIN release_tracks t ON t.id=f.release_track_id WHERE f.library_id=$1`, library).Scan(&release)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	original := currentRelease()
	writeAlbumTitle("Synthetic Retagged")
	stamp := time.Unix(1_000_000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	writer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(ctx)
	// The production album writers touch the library before writing state.
	// Hold this transaction until the scanner has taken a stale snapshot.
	if _, err = writer.Exec(ctx, `UPDATE libraries SET catalog_revision=catalog_revision WHERE id=$1`, library); err != nil {
		t.Fatal(err)
	}
	statement := `INSERT INTO album_user_state VALUES('synthetic-user',$1,'{"favorite":true}',1)`
	if cover {
		statement = `INSERT INTO artwork_overrides VALUES('synthetic-user',$1,decode('01','hex'),'synthetic-digest')`
	}
	if _, err = writer.Exec(ctx, statement, original); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
		done <- err
	}()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
waiting:
	for {
		var blocked bool
		err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
WHERE $1=ANY(pg_blocking_pids(pid)))`, int32(writer.Conn().PgConn().PID())).Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			break waiting
		}
		select {
		case err = <-done:
			t.Fatalf("scan did not wait for album writer: %v", err)
		case <-deadline.C:
			t.Fatal("scanner did not wait for the existing library holder")
		case <-ticker.C:
		}
	}
	if err = writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if currentRelease() != original {
		t.Fatal("scan detached the track from the album despite the committed manual setting")
	}
}
