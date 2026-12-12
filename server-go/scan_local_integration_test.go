//go:build linux || windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func scanIntegrationRoot(t *testing.T) (*scanLocalRoot, string) {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file, identity, validate, err := standaloneRegistrationRoot(directory, directory)
	if err != nil {
		t.Fatal(err)
	}
	if err = validate(); err != nil {
		file.Close()
		t.Fatal(err)
	}
	file.Close()
	root, err := openLocalScanRoot(directory, identity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(root.close)
	return root, directory
}

func TestLocalScanInterruptedPublicationAndRetryPostgres(t *testing.T) {
	binaryPath := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if binaryPath == "" {
		t.Skip("requires the actual built Go CLI worker")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	const library = "00000000-0000-4000-8000-000000000223"
	const session = "synthetic-session"
	s := newServer(pool, "synthetic-scan-admin", nil)
	s.metadata = newScanLocalMetadataRuntime(ctx, binaryPath)
	t.Cleanup(s.metadata.close)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
VALUES($1,'Synthetic',$2,$3,'not_scanned','{}')`, library, directory, root.identity)
	transcodeWriteWAV(t, filepath.Join(directory, "original.wav"))
	if report, err := s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil); err != nil || report["added"] != 1 {
		t.Fatalf("initial scan: %v, %v", report, err)
	}
	var original string
	if err := pool.QueryRow(ctx, `SELECT id FROM file_assets WHERE library_id=$1`, library).Scan(&original); err != nil {
		t.Fatal(err)
	}
	gate, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback(context.Background())
	row := playbackNewRow(session, "synthetic-user", "Synthetic queue", "synthetic-playback", time.Now())
	row["queue"] = []map[string]any{
		{"id": "first-occurrence", "asset_id": original},
		{"id": "second-occurrence", "asset_id": original},
	}
	row["current_entry_id"] = "second-occurrence"
	row["desired_position"] = 0.4
	if err = playbackInsertSession(ctx, gate, row); err != nil {
		t.Fatal(err)
	}
	if err = gate.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	type snapshot struct {
		assets, revision, queueVersion int
		original, playback             string
	}
	readSnapshot := func() snapshot {
		t.Helper()
		var state snapshot
		err := pool.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM file_assets WHERE library_id=l.id),
 (SELECT id FROM file_assets WHERE library_id=l.id AND relative_path='original.wav' AND status='available'),
 l.catalog_revision,p.queue_version,
 jsonb_build_array(p.queue,p.current_entry_id,p.desired_position)::text
 FROM libraries l CROSS JOIN playback_sessions p WHERE l.id=$1 AND p.id=$2`, library, session).
			Scan(&state.assets, &state.original, &state.revision, &state.queueVersion, &state.playback)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	before := readSnapshot()
	transcodeWriteWAV(t, filepath.Join(directory, "new.wav"))

	// Hold the playback version write after the scan has written its new
	// catalog and library rows, but before it can commit either of them.
	gate, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback(context.Background())
	if _, err = gate.Exec(ctx, `LOCK TABLE playback_sessions IN SHARE MODE`); err != nil {
		t.Fatal(err)
	}
	owner := scanJobsOwner(t, ctx, s, 0, false)
	job, err := owner.submit(ctx, "", library, false)
	if err != nil {
		t.Fatal(err)
	}
	owner.start()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(3 * time.Second)
	for blocked := false; !blocked; {
		err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE locktype='relation'
 AND relation='playback_sessions'::regclass AND mode='RowExclusiveLock' AND NOT granted)`).Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if !blocked {
			select {
			case <-tick.C:
			case <-deadline:
				t.Fatal("scan never reached the publication lock")
			}
		}
	}
	if during := readSnapshot(); during != before {
		t.Fatal("uncommitted scan changed the visible catalog or queue", during)
	}
	owner.close()
	if err = gate.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if final := scanJobsReadRow(t, ctx, s, job.ID); final.Status != "interrupted" || final.Progress["stage"] != "indexing" {
		t.Fatal("shutdown did not preserve the interrupted scan and progress", final)
	}
	if after := readSnapshot(); after != before {
		t.Fatal("interrupted publication left partial changes", after)
	}
	replacement := scanJobsOwner(t, ctx, s, 0, false)
	retry, err := replacement.submit(ctx, "", library, false)
	if err != nil || retry.ID == job.ID {
		t.Fatalf("scan retry did not create a fresh job: %v", err)
	}
	replacement.start()
	if final := scanJobsWaitTerminal(t, ctx, s, retry.ID); final.Status != "complete" || final.Progress["added"] != float64(1) {
		t.Fatal("retry did not publish exactly one new track", final)
	}
	expected := before
	expected.assets++
	expected.revision++
	expected.queueVersion++
	if after := readSnapshot(); after != expected {
		t.Fatal("retry changed existing track ID or playback state", after)
	}
}

func TestLocalScanArtistSplitSurvivesRetagging(t *testing.T) {
	binaryPath := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if binaryPath == "" {
		t.Skip("requires the actual built Go CLI worker")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	const library = "00000000-0000-4000-8000-000000000221"
	const token = "synthetic-split-rescan-admin"
	const compound = "Synthetic A & Synthetic B"
	s := newServer(pool, token, nil)
	s.metadata = newScanLocalMetadataRuntime(ctx, binaryPath)
	t.Cleanup(s.metadata.close)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
VALUES($1,'Synthetic',$2,$3,'not_scanned','{}')`, library, directory, root.identity)

	writeTrack := func(filename, title, artists string) {
		t.Helper()
		filename = filepath.Join(directory, filename)
		transcodeWriteWAV(t, filename)
		wav, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		tag := scanID3TestTag(4, 0,
			scanID3TestFrame(4, "TIT2", 0, []byte("\x03"+title)),
			scanID3TestFrame(4, "TALB", 0, []byte("\x03Synthetic Album")),
			scanID3TestFrame(4, "TPE1", 0, []byte("\x03"+compound)),
			scanID3TestFrame(4, "TXXX", 0, []byte("\x03ARTISTS\x00"+artists)),
			scanID3TestFrame(4, "TEXT", 0, []byte("\x03Synthetic B")),
		)
		wav = append(wav, "id3 "...)
		wav = binary.LittleEndian.AppendUint32(wav, uint32(len(tag)))
		wav = append(wav, tag...)
		if len(tag)%2 != 0 {
			wav = append(wav, 0)
		}
		binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
		if err = os.WriteFile(filename, wav, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeTrack("a.wav", "Synthetic One", compound+"\x00Synthetic A")
	writeTrack("b.wav", "Synthetic Two", compound)
	report, err := s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["status"] != "complete" || report["added"] != 2 {
		t.Fatalf("initial scan: %v, %v", report, err)
	}

	auth := "Bearer " + token
	path := "/api/browse/artists/" + scanArtistIdentity(compound, nil) + "/split"
	source := artistEditHTTP(t, s, "GET", path, auth, nil, 200)
	input := map[string]any{"expected_revision": source["revision"], "names": []string{"Synthetic A", "Synthetic B"}}
	preview := artistEditHTTP(t, s, "POST", path+"-preview", auth, input, 200)
	previewItems := preview["items"].([]any)
	if len(previewItems) != 2 {
		t.Fatal("split must include both tracks", preview)
	}
	ids := make([]string, 0, 2)
	assertCredits := func(values []any) {
		t.Helper()
		want := map[string]int{"primary:Synthetic A": 1, "primary:Synthetic B": 1, "lyricist:Synthetic B": 1}
		got := make(map[string]int)
		for _, value := range values {
			credit := value.(map[string]any)
			got[credit["role"].(string)+":"+credit["name"].(string)]++
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("split credits = %v, want %v", got, want)
		}
	}
	for _, value := range previewItems {
		item := value.(map[string]any)
		ids = append(ids, item["id"].(string))
		assertCredits(item["after"].([]any))
	}
	input["preview_revision"] = preview["preview_revision"]
	artistEditHTTP(t, s, "POST", path, auth, input, 200)
	writeTrack("a.wav", "Synthetic One Retagged", compound+"\x00Synthetic A")
	writeTrack("b.wav", "Synthetic Two Retagged", compound)
	report, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["status"] != "complete" || report["updated"] != 2 {
		t.Fatalf("retagged scan: %v, %v", report, err)
	}
	for _, id := range ids {
		result := artistEditHTTP(t, s, "GET", "/api/assets/"+id+"/artists", auth, nil, 200)
		assertCredits(result["artist_credits"].([]any))
		if result["manual"] != true || !reflect.DeepEqual(result["artist_display"], []any{compound}) {
			t.Fatal("retagging lost the manual split or original artist tag", result)
		}
	}
	matches := artistEditHTTP(t, s, "POST", "/api/catalog/query", auth, map[string]any{
		"artist_id": scanArtistIdentity("Synthetic B", nil), "artist_role": "lyricist", "include_unavailable": false,
	}, 200)["items"].([]any)
	if len(matches) != 2 {
		t.Fatalf("expected both retagged tracks in role query, got %d", len(matches))
	}

	filename := filepath.Join(directory, "a.wav")
	before, err := os.Stat(filename)
	if err != nil {
		t.Fatal(err)
	}
	var assetID string
	if err = pool.QueryRow(ctx, `SELECT id FROM file_assets WHERE library_id=$1 AND relative_path='a.wav'`, library).Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	writeTrack("a.wav", "Synthetic One Verified", compound+"\x00Synthetic A")
	if err = os.Chtimes(filename, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(filename)
	if err != nil || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("test rewrite must preserve file size and modification time", err)
	}
	assertTitle := func(want string) {
		t.Helper()
		var title string
		if err := pool.QueryRow(ctx, `SELECT tags->>'title' FROM file_assets WHERE id=$1`, assetID).Scan(&title); err != nil || title != want {
			t.Fatalf("title = %q, want %q: %v", title, want, err)
		}
	}
	report, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["unchanged"] != 2 {
		t.Fatalf("ordinary scan should keep the existing fast path: %v, %v", report, err)
	}
	assertTitle("Synthetic One Retagged")

	owner := scanJobsOwner(t, ctx, s, 0, false)
	verifyPath := "/api/libraries/" + library + "/verify-scan"
	artistEditHTTP(t, s, "POST", verifyPath, "Bearer invalid-synthetic-token", nil, 401)
	request := artistEditHTTP(t, s, "POST", verifyPath, auth, nil, 202)
	jobID := request["id"].(string)
	retry := artistEditHTTP(t, s, "POST", verifyPath, auth, nil, 202)
	if retry["id"] != jobID {
		t.Fatal("verification retry must join the active job")
	}
	artistEditHTTP(t, s, "POST", "/api/libraries/"+library+"/scans", auth, nil, 409)
	owner.start()
	result := scanJobsWaitTerminal(t, ctx, s, jobID)
	if result.Status != "complete" || result.Progress["verify_contents"] != true ||
		result.Progress["files_read"] != float64(2) || result.Progress["updated"] != float64(1) ||
		result.Progress["unchanged"] != float64(1) {
		t.Fatal("verification should update only the changed file", result)
	}
	assertTitle("Synthetic One Verified")
	credits := artistEditHTTP(t, s, "GET", "/api/assets/"+assetID+"/artists", auth, nil, 200)
	assertCredits(credits["artist_credits"].([]any))
	if credits["manual"] != true {
		t.Fatal("verification lost the manual split", credits)
	}
	readRevision := func() int64 {
		t.Helper()
		var revision int64
		if err := pool.QueryRow(ctx, `SELECT catalog_revision FROM libraries WHERE id=$1`, library).Scan(&revision); err != nil {
			t.Fatal(err)
		}
		return revision
	}
	revision := readRevision()
	request = artistEditHTTP(t, s, "POST", verifyPath, auth, nil, 202)
	result = scanJobsWaitTerminal(t, ctx, s, request["id"].(string))
	if result.Status != "complete" || result.Progress["unchanged"] != float64(2) ||
		result.Progress["updated"] != float64(0) || readRevision() != revision {
		t.Fatal("verification of identical originals must keep the catalog version", result)
	}
}

func TestLocalFolderScanPreservesOtherFolders(t *testing.T) {
	binaryPath := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if binaryPath == "" {
		t.Skip("requires the actual built Go CLI worker")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	const library = "00000000-0000-4000-8000-000000000225"
	const token = "synthetic-folder-scan-admin"
	const target = "Album/Nested"
	const sibling = "Album/Nested-extra"
	s := newServer(pool, token, nil)
	s.metadata = newScanLocalMetadataRuntime(ctx, binaryPath)
	t.Cleanup(s.metadata.close)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
VALUES($1,'Synthetic',$2,$3,'not_scanned','{}')`, library, directory, root.identity)
	at := func(relative string) string { return filepath.Join(directory, filepath.FromSlash(relative)) }
	for _, folder := range []string{target, sibling} {
		if err := os.MkdirAll(at(folder), 0700); err != nil {
			t.Fatal(err)
		}
	}
	keep, remove, outside, added := target+"/keep.wav", target+"/remove.wav", sibling+"/outside.wav", target+"/added.wav"
	for _, name := range []string{keep, remove, outside} {
		transcodeWriteWAV(t, at(name))
	}
	report, err := s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["added"] != 3 {
		t.Fatalf("initial scan: %v, %v", report, err)
	}
	type asset struct{ id, status string }
	readAsset := func(relative string) asset {
		t.Helper()
		var item asset
		if err := pool.QueryRow(ctx, `SELECT id,status FROM file_assets WHERE library_id=$1 AND relative_path=$2`, library, relative).Scan(&item.id, &item.status); err != nil {
			t.Fatal(err)
		}
		return item
	}
	initialKeep, initialRemove, initialOutside := readAsset(keep), readAsset(remove), readAsset(outside)
	before, err := scanLocalReadLibrary(ctx, pool, library, false)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(at(remove))
	if err != nil {
		t.Fatal(err)
	}
	data[44] ^= 1 // A new original rather than a move of the removed file.
	if err = os.WriteFile(at(added), data, 0600); err != nil {
		t.Fatal(err)
	}
	outsideInfo, err := os.Stat(at(outside))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{remove, outside} {
		if err = os.Remove(at(name)); err != nil {
			t.Fatal(err)
		}
	}
	owner := scanJobsOwner(t, ctx, s, 0, false)
	auth, route := "Bearer "+token, "/api/libraries/"+library+"/folder-scan"
	artistEditHTTP(t, s, "POST", route, auth, map[string]string{"path": "../Album"}, 422)
	artistEditHTTP(t, s, "POST", route, "Bearer invalid-synthetic-token", map[string]string{"path": target}, 401)
	request := artistEditHTTP(t, s, "POST", route, auth, map[string]string{"path": target}, 202)
	retry := artistEditHTTP(t, s, "POST", route, auth, map[string]string{"path": target}, 202)
	if request["id"] != retry["id"] {
		t.Fatal("repeated folder scan did not join the queued job")
	}
	artistEditHTTP(t, s, "POST", route, auth, map[string]string{"path": sibling}, 409)
	owner.start()
	result := scanJobsWaitTerminal(t, ctx, s, request["id"].(string))
	if result.Status != "complete" || result.Progress["folder_path"] != target ||
		result.Progress["added"] != float64(1) || result.Progress["missing"] != float64(1) {
		t.Fatal("folder scan did not publish only the selected changes", result)
	}
	initialRemove.status = "missing"
	if readAsset(keep) != initialKeep || readAsset(remove) != initialRemove || readAsset(outside) != initialOutside || readAsset(added).status != "available" {
		t.Fatal("folder scan changed an existing ID or marked the sibling missing")
	}
	after, err := scanLocalReadLibrary(ctx, pool, library, false)
	if err != nil || !reflect.DeepEqual(before.Last, after.Last) || before.Status != after.Status || after.Revision != before.Revision+1 {
		t.Fatal("folder scan replaced the last full scan state", err)
	}
	request = artistEditHTTP(t, s, "POST", route, auth, map[string]string{"path": "Album/nested"}, 202)
	result = scanJobsWaitTerminal(t, ctx, s, request["id"].(string))
	if result.Status != "failed" || result.Progress["message"] == nil || readAsset(outside) != initialOutside {
		t.Fatal("noncanonical path changed catalog state", result)
	}
	transcodeWriteWAV(t, at(outside))
	if err = os.Chtimes(at(outside), outsideInfo.ModTime(), outsideInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	report, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	groups, _ := report["album_groups"].(map[string]any)
	if err != nil || report["updated"] != 0 || groups == nil || groups["skipped_unchanged"] == true {
		t.Fatal("the next full scan must reconcile albums after a scoped change", report, err)
	}
	owner.close()
	scheduler := scanJobsOwner(t, ctx, s, 5*time.Minute, false)
	now := time.Now().UTC()
	scanJobsSQL(t, ctx, pool, `UPDATE libraries SET last_scan=$2 WHERE id=$1`, library, playbackStamp(now.Add(-6*time.Minute)))
	due, err := scheduler.enqueueDue(ctx, now)
	if err != nil || len(due) != 1 || due[0].Library != library || due[0].operation() != (scanOperation{}) {
		t.Fatal("a recent folder job must not postpone a scheduled full scan", due, err)
	}
}

func TestLocalScanBackfillsArtistRolesFromStoredTags(t *testing.T) {
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	_, directory := scanIntegrationRoot(t)
	probe, identity, validate, err := standaloneRegistrationRoot(directory, directory)
	if err != nil {
		t.Fatal(err)
	}
	err = validate()
	probe.Close()
	if err != nil {
		t.Fatal(err)
	}
	const library = "00000000-0000-4000-8000-000000000201"
	const release = "00000000-0000-4000-8000-000000000202"
	const token = "synthetic-artist-backfill-admin"
	s := newServer(pool, token, nil)
	s.metadata = newScanLocalMetadataRuntime(ctx, "")
	t.Cleanup(s.metadata.close)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report,catalog_revision)
VALUES($1,'Synthetic',$2,$3,'complete','{"album_group_version":1}',1)`, library, directory, identity)
	scanJobsSQL(t, ctx, pool, `INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,'synthetic','Synthetic')`, release, library)
	ids := []string{"00000000-0000-4000-8000-000000000203", "00000000-0000-4000-8000-000000000204", "00000000-0000-4000-8000-000000000205"}
	names := []string{"unchanged.wav", "manual.wav", "missing.wav"}
	tags := map[string]any{"title": "Synthetic", "album": "Synthetic", "artist": []string{"Synthetic Artist"}}
	tagKeys := [][3]string{
		{"TEXT", "TPE4", "TPE3"},
		{"----:com.apple.iTunes:LYRICIST", "----:com.apple.iTunes:REMIXER", "----:com.apple.iTunes:CONDUCTOR"},
		{"lyricist", "remixer", "conductor"},
	}
	outside := filepath.Join(t.TempDir(), names[2])
	for i, id := range ids {
		keys := tagKeys[i]
		raw := map[string]any{keys[0]: []string{"Synthetic Lyricist"}, keys[1]: []string{"Synthetic Remix"}, keys[2]: []string{"Synthetic Conductor"}}
		raw["R128_TRACK_GAIN"] = []string{"-2816"}
		raw["legacy_padding"] = []string{"\x00"}
		raw["R128_ALBUM_GAIN"] = []string{"-2048", "-2048"}
		legacyHash, err := scanArtistHash([]any{scanArtistIndexVersion, tags, raw, nil})
		if err != nil {
			t.Fatal(err)
		}
		filename := filepath.Join(directory, names[i])
		transcodeWriteWAV(t, filename)
		info, err := os.Stat(filename)
		if err != nil {
			t.Fatal(err)
		}
		size, mtime := scanLocalStat(info)
		status := "available"
		if i == 2 {
			if err = os.Rename(filename, outside); err != nil {
				t.Fatal(err)
			}
			status = "missing"
		}
		scanJobsSQL(t, ctx, pool, `INSERT INTO recordings VALUES($1)`, id)
		scanJobsSQL(t, ctx, pool, `INSERT INTO release_tracks VALUES($1,$2,$1)`, id, release)
		scanJobsSQL(t, ctx, pool, `INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,tags,raw_tags,search_text,added_at)
VALUES($1,$2,$1,$3,$4,$5,$1,$6,$7::jsonb,$8::json,'synthetic','2024-01-01')`, id, library, names[i], size, mtime, status, tags, raw)
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err = scanIndexArtists(ctx, tx, id, library, tags, nil); err != nil {
			t.Fatal(err)
		}
		if err = scanRefreshCatalog(ctx, tx, id, tags); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		scanJobsSQL(t, ctx, pool, `UPDATE artist_indexes SET source_hash=$2 WHERE asset_id=$1`, id, legacyHash)
	}
	manual := "/api/assets/" + ids[1] + "/artists"
	auth := "Bearer " + token
	artistEditHTTP(t, s, "PUT", manual, auth, map[string]any{"expected_version": 1,
		"credits": []any{map[string]any{"name": "Manual Conductor", "role": "conductor"}}}, 200)
	scanJobsSQL(t, ctx, pool, `CREATE FUNCTION reject_artist_tag_upgrade() RETURNS trigger LANGUAGE plpgsql AS $test$
BEGIN
  IF OLD.override::jsonb <> 'null'::jsonb THEN RAISE EXCEPTION 'synthetic interruption'; END IF;
  RETURN NEW;
END $test$;
CREATE TRIGGER reject_artist_tag_upgrade BEFORE UPDATE ON artist_indexes
FOR EACH ROW EXECUTE FUNCTION reject_artist_tag_upgrade()`)
	if _, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil); err == nil {
		t.Fatal("interrupted backfill unexpectedly committed")
	}
	var marked, r128Marked bool
	var partial int
	if err = pool.QueryRow(ctx, `SELECT scan_report::jsonb ? 'artist_tag_version', scan_report::jsonb ? 'r128_tag_version',
 (SELECT count(*) FROM track_artists WHERE role='lyricist') +
 (SELECT count(*) FROM file_assets WHERE library_id=$1 AND tags ? 'r128_track_gain')
 FROM libraries WHERE id=$1`, library).Scan(&marked, &r128Marked, &partial); err != nil || marked || r128Marked || partial != 0 {
		t.Fatalf("interrupted backfill left markers or partial tags: %v %v %d %v", marked, r128Marked, partial, err)
	}
	scanJobsSQL(t, ctx, pool, `DROP TRIGGER reject_artist_tag_upgrade ON artist_indexes`)
	report, err := s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["artist_tag_files"] != 3 || report["r128_tag_version"] != 1 || report["unchanged"] != 2 {
		t.Fatalf("stored tag backfill: %v, %v", report, err)
	}
	var gainRows int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM file_assets WHERE library_id=$1
 AND tags->>'r128_track_gain'='-2816' AND NOT tags ? 'r128_album_gain'`, library).Scan(&gainRows); err != nil || gainRows != 3 {
		t.Fatalf("stored R128 gain was not projected for the same assets: %d %v", gainRows, err)
	}
	for _, id := range []string{ids[0], ids[2]} {
		var roles []string
		if err = pool.QueryRow(ctx, `SELECT array_agg(role ORDER BY role) FROM track_artists WHERE asset_id=$1`, id).Scan(&roles); err != nil ||
			!reflect.DeepEqual(roles, []string{"conductor", "lyricist", "primary", "remixer"}) {
			t.Fatalf("backfilled roles = %v, %v", roles, err)
		}
	}
	query := map[string]any{"artist_id": scanArtistIdentity("Synthetic Lyricist", nil), "artist_role": "lyricist", "include_unavailable": false}
	matches := artistEditHTTP(t, s, "POST", "/api/catalog/query", auth, query, 200)
	items := matches["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != ids[0] {
		t.Fatal("role query included a missing or manually overridden credit", matches)
	}
	current := artistEditHTTP(t, s, "GET", manual, auth, nil, 200)
	credits := current["artist_credits"].([]any)
	if len(credits) != 1 || credits[0].(map[string]any)["name"] != "Manual Conductor" || current["manual"] != true {
		t.Fatal("backfill replaced manual credits", current)
	}
	reset := artistEditHTTP(t, s, "PUT", manual, auth, map[string]any{"expected_version": current["version"], "credits": nil}, 200)
	if len(reset["artist_credits"].([]any)) != 4 || reset["manual"] != false {
		t.Fatal("returning to file tags did not restore roles", reset)
	}
	if err = os.Rename(outside, filepath.Join(directory, names[2])); err != nil {
		t.Fatal(err)
	}
	report, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["artist_tag_files"] != nil || report["unchanged"] != 3 || s.metadata.count != 0 {
		t.Fatalf("repeated scan = %v, %v", report, err)
	}
	var restored string
	if err = pool.QueryRow(ctx, `SELECT status FROM file_assets WHERE id=$1`, ids[2]).Scan(&restored); err != nil || restored != "available" {
		t.Fatalf("restored file status = %q, %v", restored, err)
	}
	matches = artistEditHTTP(t, s, "POST", "/api/catalog/query", auth, query, 200)
	if len(matches["items"].([]any)) != 3 {
		t.Fatal("restored files and file-tag reset must be visible to role queries", matches)
	}
	const first = "11111111-1111-4111-8111-111111111111"
	const second = "22222222-2222-4222-8222-222222222222"
	var tagJSON, rawJSON []byte
	if err = pool.QueryRow(ctx, `SELECT tags,raw_tags FROM file_assets WHERE id=$1`, ids[0]).Scan(&tagJSON, &rawJSON); err != nil {
		t.Fatal(err)
	}
	var storedTags, raw map[string]any
	if err = tracksDecode(tagJSON, &storedTags); err != nil {
		t.Fatal(err)
	}
	if err = tracksDecode(rawJSON, &raw); err != nil {
		t.Fatal(err)
	}
	raw["ARTISTS"], raw["MUSICBRAINZ_ARTISTID"] = []string{"Synthetic A", "Synthetic B"}, []string{first, second}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err = scanIndexArtists(ctx, tx, ids[0], library, storedTags, raw); err != nil {
		t.Fatal(err)
	}
	// A separate well-formed file must not cause the ambiguous credits to
	// inherit IDs or redirect to the other artist during reconciliation.
	if err = scanIndexArtists(ctx, tx, ids[1], library, storedTags, raw); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	denseJSON, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, pool, `UPDATE file_assets SET raw_tags=$2::json WHERE id=$1`, ids[1], string(denseJSON))
	delete(raw, "ARTISTS")
	raw["ＡＲＴＩＳＴＳ"] = []string{"Synthetic A", "\u3000", "Synthetic B"}
	sparseJSON, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, pool, `UPDATE file_assets SET raw_tags=$2::json WHERE id=$1`, ids[0], string(sparseJSON))
	scanJobsSQL(t, ctx, pool, `UPDATE libraries SET scan_report=jsonb_set(scan_report::jsonb,'{artist_tag_version}','1')::json WHERE id=$1`, library)
	report, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["artist_tag_files"] != 1 || report["artist_tag_version"] != scanArtistTagBackfillVersion || s.metadata.count != 0 {
		t.Fatalf("sparse-tag backfill must touch only the affected file without reading audio: %v, %v", report, err)
	}
	var named, identified int
	if err = pool.QueryRow(ctx, `SELECT count(*),count(a.musicbrainz_id) FROM track_artists ta
 JOIN artists a ON a.id=ta.artist_id WHERE ta.asset_id=$1 AND ta.role='primary'`, ids[0]).Scan(&named, &identified); err != nil || named != 2 || identified != 0 {
		t.Fatalf("sparse tag credits = %d named, %d identified, %v", named, identified, err)
	}
	var redirects int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM artist_redirects WHERE source_id=ANY($1::varchar[])`,
		[]string{scanArtistIdentity("Synthetic A", nil), scanArtistIdentity("Synthetic B", nil)}).Scan(&redirects); err != nil || redirects != 0 {
		t.Fatalf("ambiguous credits redirected to identified names: %d, %v", redirects, err)
	}
}

// The same actual CLI worker is exercised on Linux and Windows. No production
// music, PostgreSQL database, token or host configuration is touched.
func TestLocalScanMetadataIntegration(t *testing.T) {
	binary := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if binary == "" {
		t.Skip("requires the actual built Go CLI worker")
	}
	root, directory := scanIntegrationRoot(t)
	names := []string{"a.WAV", "z.wav", "한글 日本 🎵/song.wav"}
	if err := os.Mkdir(filepath.Join(directory, "한글 日本 🎵"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		transcodeWriteWAV(t, filepath.Join(directory, filepath.FromSlash(name)))
	}
	if err := os.WriteFile(filepath.Join(directory, "ignored.txt"), []byte("not music"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	worker := newScanLocalMetadataRuntime(ctx, binary)
	defer worker.close()
	var hashes []string
	for round := 0; round < 2; round++ {
		var seen []string
		err := root.walk(ctx, func(file scanLocalFile) error {
			seen = append(seen, file.Relative)
			if _, err := file.File.Write([]byte("changed")); err == nil {
				return errors.New("scanner supplied a writable handle")
			}
			if _, err := file.File.Seek(17, io.SeekStart); err != nil {
				return err
			}
			tags, raw, err := worker.extract(ctx, file, "synthetic")
			if err != nil {
				return err
			}
			if position, err := file.File.Seek(0, io.SeekCurrent); err != nil || position != 17 {
				return errors.New("metadata worker changed scanner file position")
			}
			if tags["sample_rate"] != 44100 || tags["channels"] != 2 || tags["bit_depth"] != 16 || tags["duration"] != float64(2) || len(raw) != 0 {
				t.Fatalf("incorrect WAV metadata: %v %v", tags, raw)
			}
			digest, err := hashLocalScanFile(ctx, file)
			if err != nil {
				return err
			}
			content, err := os.ReadFile(filepath.Join(directory, filepath.FromSlash(file.Relative)))
			if err != nil {
				return err
			}
			want := sha256.Sum256(content)
			if digest != hex.EncodeToString(want[:]) {
				return errors.New("descriptor hash differs from original")
			}
			if round == 0 {
				hashes = append(hashes, digest)
			} else if digest != hashes[len(seen)-1] {
				return errors.New("metadata extraction changed original bytes")
			}
			info, err := scanReconcileStat(root, file.Relative)
			if err != nil {
				return err
			}
			size, mtime := scanLocalStat(info)
			if size != file.Size || mtime != file.MtimeNS {
				return errors.New("reconciliation lost the scanned file version")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(seen, names) {
			t.Fatalf("walk order/count changed: %v", seen)
		}
	}
	if worker.command == nil || worker.count != 6 {
		t.Fatal("actual worker was not reused across scans")
	}
	// Crossing the worker budget must reap the old child and start a fresh one.
	err := root.walk(ctx, func(file scanLocalFile) error {
		if file.Relative != names[0] {
			return nil
		}
		first := worker.command
		for i := 0; i < 27; i++ {
			if _, err := worker.properties(ctx, file); err != nil {
				return err
			}
		}
		if first.ProcessState == nil || worker.command == nil || worker.command == first || worker.count != 1 {
			return errors.New("32-request worker retirement did not reap/restart")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	last := worker.command
	worker.close()
	if worker.command != nil || worker.control != nil || last.ProcessState == nil {
		t.Fatal("worker survived owner close")
	}
	if _, err := worker.properties(context.Background(), scanLocalFile{}); !errors.Is(err, context.Canceled) {
		t.Fatal("closed owner accepted a request", err)
	}
	old := filepath.Join(directory, "z.wav")
	if err := os.Rename(old, filepath.Join(directory, "moved.wav")); err != nil {
		t.Fatal(err)
	}
	if _, err := scanReconcileStat(root, "z.wav"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing path was accepted", err)
	}
	if _, err := scanReconcileStat(root, "moved.wav"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../outside.wav", "./a.WAV", "/a.WAV", "", ".."} {
		if _, err := scanReconcileStat(root, name); err == nil {
			t.Fatal("reconciliation accepted an invalid path")
		}
	}
}

func TestLocalScanUnavailablePublishesTypedJobFailure(t *testing.T) {
	binary := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if binary == "" {
		t.Skip("requires the actual built Go CLI worker")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	const library = "00000000-0000-4000-8000-000000000245"
	const token = "synthetic-unavailable-scan-admin"
	s := newServer(pool, token, nil)
	s.metadata = newScanLocalMetadataRuntime(ctx, binary)
	t.Cleanup(s.metadata.close)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
VALUES($1,'Synthetic',$2,$3,'not_scanned','{}')`, library, directory, root.identity)
	transcodeWriteWAV(t, filepath.Join(directory, "original.wav"))
	if report, err := s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil); err != nil || report["added"] != 1 {
		t.Fatalf("synthetic initial scan: %v, %v", report, err)
	}
	if err := os.Rename(directory, directory+"-unmounted"); err != nil {
		t.Fatal(err)
	}
	owner := scanJobsOwner(t, ctx, s, 0, false)
	admin := "Bearer " + token
	queued := artistEditHTTP(t, s, "POST", "/api/libraries/"+library+"/scans", admin, nil, 202)
	id := queued["id"].(string)
	owner.start()
	scanJobsWaitTerminal(t, ctx, s, id)
	result := artistEditHTTP(t, s, "GET", "/api/scans/"+id, admin, nil, 200)
	failure, ok := result["failure"].(map[string]any)
	if !ok || failure["code"] != string(scanStorageUnavailable) ||
		result["status"] != "failed" || result["error"] != nil ||
		result["progress"].(map[string]any)["status"] != "unavailable" {
		t.Fatal("atomic unavailable publish lost its typed failure or changed its legacy report")
	}
	var available bool
	if err := pool.QueryRow(ctx, `SELECT status='available' FROM file_assets WHERE library_id=$1`, library).Scan(&available); err != nil || !available {
		t.Fatalf("unavailable scan changed the indexed file: %v", err)
	}
}

func TestLocalScanManualRetryPreservesFolderAndBlocksRootApply(t *testing.T) {
	binary := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if binary == "" {
		t.Skip("requires the actual built Go CLI worker")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	const library = "00000000-0000-4000-8000-000000000250"
	const token = "synthetic-folder-retry-admin"
	admin := "Bearer " + token
	s := newServer(pool, token, nil)
	s.lifecycle = &standaloneLifecycle{config: standaloneSettings{allowedRoots: []string{filepath.Dir(directory)}}}
	s.metadata = newScanLocalMetadataRuntime(ctx, binary)
	t.Cleanup(s.metadata.close)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
VALUES($1,'Synthetic',$2,$3,'not_scanned','{}')`, library, directory, root.identity)
	transcodeWriteWAV(t, filepath.Join(directory, "outside-folder.wav"))
	owner := scanJobsOwner(t, ctx, s, 0, false)
	folder := artistEditHTTP(t, s, "POST", "/api/libraries/"+library+"/folder-scan", admin, map[string]any{"path": "Target"}, 202)
	owner.start()
	path := "/api/scans/" + folder["id"].(string)
	scanJobsWaitTerminal(t, ctx, s, folder["id"].(string))
	failed := artistEditHTTP(t, s, "GET", path, admin, nil, 200)
	if failed["status"] != "failed" || failed["operation"].(map[string]any)["folder_path"] != "Target" {
		t.Fatalf("missing target did not fail with durable scope: %#v", failed)
	}
	if err := os.Mkdir(filepath.Join(directory, "Target"), 0700); err != nil {
		t.Fatal(err)
	}
	transcodeWriteWAV(t, filepath.Join(directory, "Target", "inside-folder.wav"))
	retry := artistEditHTTP(t, s, "POST", path+"/retry", admin, map[string]any{}, 202)
	retried := scanJobsWaitTerminal(t, ctx, s, retry["id"].(string))
	if retried.Status != "complete" || retried.Progress["folder_path"] != "Target" {
		t.Fatalf("retry did not complete the original folder: %#v", retried)
	}
	var indexed []string
	if err := pool.QueryRow(ctx, `SELECT array_agg(relative_path ORDER BY relative_path) FROM file_assets WHERE library_id=$1`, library).Scan(&indexed); err != nil ||
		!reflect.DeepEqual(indexed, []string{"Target/inside-folder.wav"}) {
		t.Fatalf("retry escaped original folder: %v, %v", indexed, err)
	}

	owner.close()
	owner = scanJobsOwner(t, ctx, s, 0, false)
	scanJobsSQL(t, ctx, pool, `UPDATE libraries SET status='unavailable' WHERE id=$1`, library)
	applied, err := owner.submitOperation(ctx, admin, library, true, scanOperation{Recovery: "apply", VerificationID: "synthetic-proof"})
	if err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, pool, `UPDATE scan_jobs SET status='failed',progress='{"stage":"done"}' WHERE id=$1`, applied.ID)
	blocked := artistEditHTTP(t, s, "GET", "/api/scans/"+applied.ID, admin, nil, 200)
	if blocked["retry"].(map[string]any)["reason"] != "root_verification_required" {
		t.Fatal("root apply failed to require a new verification")
	}
	artistEditHTTP(t, s, "POST", "/api/scans/"+applied.ID+"/retry", admin, map[string]any{}, 409)

	verify, err := owner.submitOperation(ctx, admin, library, true, scanOperation{Recovery: "verify"})
	if err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, pool, `UPDATE scan_jobs SET status='failed',progress='{"stage":"done"}' WHERE id=$1`, verify.ID)
	reverified := artistEditHTTP(t, s, "POST", "/api/scans/"+verify.ID+"/retry", admin, map[string]any{}, 202)
	if reverified["operation"].(map[string]any)["kind"] != "root_verify" {
		t.Fatal("root verification was not retained")
	}
	content, err := os.ReadFile(filepath.Join(directory, "Target", "inside-folder.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(directory, directory+"-previous"); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(directory, "Target"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(directory, "Target", "inside-folder.wav"), content, 0600); err != nil {
		t.Fatal(err)
	}
	owner.start()
	verified := scanJobsWaitTerminal(t, ctx, s, reverified["id"].(string))
	if verified.Status != "complete" || verified.Progress["eligible"] != true || verified.Progress["recovery"] != "verify" {
		t.Fatalf("retry did not produce a fresh read-only root proof: %#v", verified)
	}
	var identity string
	if err := pool.QueryRow(ctx, `SELECT root_identity FROM libraries WHERE id=$1`, library).Scan(&identity); err != nil || identity != root.identity {
		t.Fatal("read-only root retry rebound the library", err)
	}

}

func TestLocalAutomaticScanRetriesMissingStorageAndPreservesExistingLinks(t *testing.T) {
	binary := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if binary == "" {
		t.Skip("requires the actual built Go CLI worker")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	const library = "00000000-0000-4000-8000-000000000247"
	s := newServer(pool, "synthetic-recovery-owner", nil)
	s.metadata = newScanLocalMetadataRuntime(ctx, binary)
	t.Cleanup(s.metadata.close)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
 VALUES($1,'Synthetic',$2,$3,'not_scanned','{}')`, library, directory, root.identity)
	transcodeWriteWAV(t, filepath.Join(directory, "original.wav"))
	if report, err := s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil); err != nil || report["added"] != 1 {
		t.Fatalf("initial scan: %v, %v", report, err)
	}
	var asset, release string
	if err := pool.QueryRow(ctx, `SELECT a.id,t.release_id FROM file_assets a JOIN release_tracks t ON t.id=a.release_track_id WHERE a.library_id=$1`, library).Scan(&asset, &release); err != nil {
		t.Fatal(err)
	}
	scanJobsSQL(t, ctx, pool, `INSERT INTO playlists(id,owner_id,name,kind,entries,sort_by,"limit",version)
 VALUES('synthetic-preserved','owner','Synthetic','STATIC',json_build_array($1::varchar),'title',100,1)`, asset)
	scanJobsSQL(t, ctx, pool, `INSERT INTO album_user_state(user_id,release_id,"values",version)
 VALUES('owner',$1,'{"favorite":true}',1)`, release)
	scanJobsSQL(t, ctx, pool, `UPDATE libraries SET last_scan=$2 WHERE id=$1`, library, playbackStamp(time.Now().UTC().Add(-48*time.Hour)))
	offlinePath := directory + "-offline"
	if err := os.Rename(directory, offlinePath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Rename(offlinePath, directory) })
	// The mountpoint can still exist after a disconnect, with a different inode.
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	state := func(owner *scanJobsRuntime, instant time.Time) autoScanState {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		value, err := owner.autoScanState(ctx, tx, library, instant, scanScheduled)
		if err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		return value
	}
	enqueue := func(owner *scanJobsRuntime, instant time.Time, count int) string {
		t.Helper()
		jobs, err := owner.enqueueDue(ctx, instant)
		if err != nil || len(jobs) != count {
			t.Fatalf("expected %d queued scans, got %d: %v", count, len(jobs), err)
		}
		if count == 1 {
			return jobs[0].ID
		}
		return ""
	}
	checkLinks := func() {
		t.Helper()
		var linked bool
		err := pool.QueryRow(ctx, `SELECT EXISTS(
 SELECT 1 FROM file_assets a JOIN release_tracks t ON t.id=a.release_track_id
 JOIN album_user_state u ON u.release_id=t.release_id AND u.user_id='owner'
 JOIN playlists p ON p.id='synthetic-preserved'
 WHERE a.id=$1 AND a.status='available' AND t.release_id=$2
 AND (u."values"->>'favorite')::boolean AND p.entries::jsonb=jsonb_build_array(a.id))`, asset, release).Scan(&linked)
		if err != nil || !linked {
			t.Fatalf("original item, album, preference or playlist link changed: %v", err)
		}
	}
	owner := scanJobsOwner(t, ctx, s, 24*time.Hour, false)
	owner.start()
	next := time.Now().UTC()
	for n := range 4 {
		id := enqueue(owner, next, 1)
		scanJobsWaitTerminal(t, ctx, s, id)
		job, err := scanJobRow(pool.QueryRow(ctx, "SELECT "+scanJobColumns+" FROM scan_jobs WHERE id=$1", id))
		if err != nil || job.Status != "failed" || job.Failure == nil || job.Failure.Code != scanStorageUnavailable {
			t.Fatalf("wrong terminal outcome after NAS outage: %+v, %v", job, err)
		}
		checkLinks()
		now := time.Now().UTC()
		report := state(owner, now)
		if report.Status != "waiting" || report.Reason != "storage_recovery" || report.NextAt == nil ||
			report.ConsecutiveFailures != min(n+1, autoScanFailureLimit) {
			t.Fatalf("retry went permanently paused: %+v", report)
		}
		next, err = time.Parse(time.RFC3339Nano, *report.NextAt)
		if err != nil {
			t.Fatal(err)
		}
		enqueue(owner, next.Add(-time.Second), 0)
	}
	owner.close()
	owner = scanJobsOwner(t, ctx, s, 24*time.Hour, false)
	owner.start()
	enqueue(owner, next.Add(-time.Second), 0)
	if err := os.Remove(directory); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(offlinePath, directory); err != nil {
		t.Fatal(err)
	}
	transcodeWriteWAV(t, filepath.Join(directory, "new.wav"))
	id := enqueue(owner, next, 1)
	scanJobsWaitTerminal(t, ctx, s, id)
	checkLinks()
	var status string
	var count int
	err := pool.QueryRow(ctx, `SELECT (SELECT status FROM scan_jobs WHERE id=$1),
 (SELECT count(*) FROM file_assets WHERE library_id=$2 AND status='available')`, id, library).Scan(&status, &count)
	if err != nil || status != "complete" || count != 2 {
		t.Fatalf("storage recovery did not publish new music: %q %d, %v", status, count, err)
	}
	if report := state(owner, time.Now().UTC()); report.ConsecutiveFailures != 0 || report.Reason != "" {
		t.Fatalf("recovered library kept the retry state: %+v", report)
	}
}
