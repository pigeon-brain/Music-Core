//go:build linux || windows

package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalScanSeparatesMusicBrainzEditionsInOneFolder(t *testing.T) {
	binaryPath := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if binaryPath == "" {
		t.Skip("requires the actual built Go CLI worker")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	const library = "00000000-0000-4000-8000-000000000227"
	const firstEdition = "00000000-0000-4000-8000-0000000002a1"
	const secondEdition = "00000000-0000-4000-8000-000000000202"
	const legacyAlbum = "00000000-0000-4000-8000-000000000228"
	s := newServer(pool, "synthetic-album-identity-admin", nil)
	s.metadata = newScanLocalMetadataRuntime(ctx, binaryPath)
	t.Cleanup(s.metadata.close)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
VALUES($1,'Synthetic',$2,$3,'not_scanned','{}')`, library, directory, root.identity)

	albumFolder := filepath.Join(directory, "Synthetic Album")
	if err := os.Mkdir(albumFolder, 0700); err != nil {
		t.Fatal(err)
	}
	type taggedTrack struct{ filename, title, edition, number string }
	tracks := []taggedTrack{
		{"first-a.wav", "Synthetic First", firstEdition, "1"},
		{"first-b.wav", "Synthetic Extra", strings.ToUpper(firstEdition), "2"},
		{"second-a.wav", "Synthetic First", secondEdition, "1"},
	}
	albumTitle := "Synthetic Album"
	writeTrack := func(track taggedTrack) {
		filename := filepath.Join(albumFolder, track.filename)
		transcodeWriteWAV(t, filename)
		wav, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		frames := [][]byte{
			scanID3TestFrame(4, "TIT2", 0, []byte("\x03"+track.title)),
			scanID3TestFrame(4, "TALB", 0, []byte("\x03"+albumTitle)),
			scanID3TestFrame(4, "TPE1", 0, []byte("\x03Synthetic Artist")),
			scanID3TestFrame(4, "TPE2", 0, []byte("\x03Synthetic Artist")),
			scanID3TestFrame(4, "TRCK", 0, []byte("\x03"+track.number)),
		}
		if track.edition != "" {
			frames = append(frames, scanID3TestFrame(4, "TXXX", 0, []byte("\x03MusicBrainz Album Id\x00"+track.edition)))
		}
		tag := scanID3TestTag(4, 0, frames...)
		wav = append(wav, "id3 "...)
		wav = binary.LittleEndian.AppendUint32(wav, uint32(len(tag)))
		wav = append(wav, tag...)
		if len(tag)%2 != 0 {
			wav = append(wav, 0)
		}
		binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
		if err := os.WriteFile(filename, wav, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, track := range tracks {
		writeTrack(track)
	}

	type placement struct{ asset, recording, release string }
	readPlacements := func() [3]placement {
		t.Helper()
		var placements [3]placement
		for i, track := range tracks {
			var releaseTagMatches bool
			item := &placements[i]
			err := pool.QueryRow(ctx, `SELECT f.id,t.recording_id,t.release_id,
  f.tags->'musicbrainz_release_id'=jsonb_build_array($3::text)
FROM file_assets f JOIN release_tracks t ON t.id=f.release_track_id
WHERE f.library_id=$1 AND f.relative_path=$2 AND f.status='available'`,
				library, "Synthetic Album/"+track.filename, track.edition).Scan(&item.asset, &item.recording, &item.release, &releaseTagMatches)
			if err != nil || !releaseTagMatches {
				t.Fatalf("track %q did not retain its release tag %q: %v", track.filename, track.edition, err)
			}
		}
		return placements
	}

	report, err := s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["status"] != "complete" || report["added"] != len(tracks) {
		t.Fatalf("initial scan: %v, %v", report, err)
	}
	initial := readPlacements()
	if initial[0].release != initial[1].release {
		t.Fatal("tracks with the same MusicBrainz release ID were split")
	}
	if initial[0].release == initial[2].release {
		t.Fatal("distinct MusicBrainz release IDs shared one Core album after a successful full scan")
	}
	report, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["status"] != "complete" || report["unchanged"] != len(tracks) {
		t.Fatalf("unchanged rescan: %v, %v", report, err)
	}
	if readPlacements() != initial {
		t.Fatal("unchanged rescan changed asset, recording, or release identities")
	}

	// Reproduce the pre-existing combined release and personalized album data.
	scanJobsSQL(t, ctx, pool, `INSERT INTO releases(id,library_id,grouping_key,title)
VALUES($1,$2,'legacy-mixed-album','Synthetic Album')`, legacyAlbum, library)
	scanJobsSQL(t, ctx, pool, `UPDATE release_tracks SET release_id=$1 WHERE release_id=ANY($2::text[])`,
		legacyAlbum, []string{initial[0].release, initial[2].release})
	scanJobsSQL(t, ctx, pool, `INSERT INTO album_user_state VALUES ('synthetic-user',$1,'{"favorite":true}',4)`, legacyAlbum)
	scanJobsSQL(t, ctx, pool, `INSERT INTO artwork_states VALUES ('synthetic-user',$1,true,5)`, legacyAlbum)
	scanJobsSQL(t, ctx, pool, `INSERT INTO artwork_overrides VALUES ('synthetic-user',$1,$2,$3)`,
		legacyAlbum, []byte("synthetic cover"), strings.Repeat("d", 64))

	// Change one existing file's metadata and add another track from the
	// same tagged edition. Only the new track may get the edition key.
	changed := tracks[2]
	changed.title = "Synthetic Retagged"
	writeTrack(changed)
	path := filepath.Join(albumFolder, changed.filename)
	stamp := time.Unix(1_000_000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	newTrack := taggedTrack{"second-b.wav", "Synthetic New", secondEdition, "2"}
	writeTrack(newTrack)
	report, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["updated"] != 1 || report["added"] != 1 {
		t.Fatalf("mixed album rescan: %v, %v", report, err)
	}
	retained := initial
	for i := range retained {
		retained[i].release = legacyAlbum
	}
	if readPlacements() != retained {
		t.Fatal("legacy mixed album changed track, recording, or asset identity")
	}
	var newRelease string
	err = pool.QueryRow(ctx, `SELECT t.release_id FROM file_assets f JOIN release_tracks t ON t.id=f.release_track_id
WHERE f.library_id=$1 AND f.relative_path='Synthetic Album/second-b.wav'`, library).Scan(&newRelease)
	if err != nil || newRelease != initial[2].release {
		t.Fatalf("new track was added to the mixed album instead of its named edition: %v", err)
	}
	var intact, noCopies bool
	err = pool.QueryRow(ctx, `SELECT
  EXISTS(SELECT 1 FROM album_user_state WHERE release_id=$1 AND "values"->>'favorite'='true' AND version=4)
  AND EXISTS(SELECT 1 FROM artwork_states WHERE release_id=$1 AND hidden AND version=5)
  AND EXISTS(SELECT 1 FROM artwork_overrides WHERE release_id=$1 AND data=$2 AND digest=$3)
  AND NOT EXISTS(SELECT 1 FROM release_redirects WHERE source_id=$1),
  (SELECT count(*) FROM album_user_state)=1 AND (SELECT count(*) FROM artwork_states)=1
  AND (SELECT count(*) FROM artwork_overrides)=1`, legacyAlbum, []byte("synthetic cover"), strings.Repeat("d", 64)).Scan(&intact, &noCopies)
	if err != nil || !intact || !noCopies {
		t.Fatalf("legacy album state was moved, duplicated, or rewritten: %v", err)
	}
	for _, track := range tracks[:2] {
		if err = os.Remove(filepath.Join(albumFolder, track.filename)); err != nil {
			t.Fatal(err)
		}
	}
	report, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["missing"] != 2 {
		t.Fatalf("missing edition rescan: %v, %v", report, err)
	}
	var newAfterMissing, retainedAfterMissing string
	err = pool.QueryRow(ctx, `SELECT
 (SELECT t.release_id FROM file_assets f JOIN release_tracks t ON t.id=f.release_track_id
  WHERE f.library_id=$1 AND f.relative_path='Synthetic Album/second-b.wav'),
 (SELECT t.release_id FROM file_assets f JOIN release_tracks t ON t.id=f.release_track_id
  WHERE f.library_id=$1 AND f.relative_path='Synthetic Album/second-a.wav')`, library).Scan(&newAfterMissing, &retainedAfterMissing)
	if err != nil || newAfterMissing != newRelease || retainedAfterMissing != legacyAlbum {
		t.Fatalf("a missing edition erased evidence that the legacy album is mixed: %v", err)
	}

	ordinaryA := taggedTrack{"ordinary-a.wav", "Synthetic Ordinary A", "", "1"}
	ordinaryB := taggedTrack{"ordinary-b.wav", "Synthetic Ordinary B", "", "2"}
	albumTitle = "Ordinary Album"
	writeTrack(ordinaryA)
	writeTrack(ordinaryB)
	report, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["added"] != 2 {
		t.Fatalf("ordinary album scan: %v, %v", report, err)
	}
	ordinaryPlacement := func(relative string) placement {
		t.Helper()
		var item placement
		err := pool.QueryRow(ctx, `SELECT f.id,t.recording_id,t.release_id FROM file_assets f
JOIN release_tracks t ON t.id=f.release_track_id WHERE f.library_id=$1 AND f.relative_path=$2`,
			library, relative).Scan(&item.asset, &item.recording, &item.release)
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	ordinaryPathA, ordinaryPathB := "Synthetic Album/"+ordinaryA.filename, "Synthetic Album/"+ordinaryB.filename
	plainA, plainB := ordinaryPlacement(ordinaryPathA), ordinaryPlacement(ordinaryPathB)
	if plainA.release != plainB.release {
		t.Fatal("incomplete edition evidence split the ordinary album")
	}
	ordinaryA.edition = firstEdition
	writeTrack(ordinaryA)
	if _, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil); err != nil {
		t.Fatal(err)
	}
	if ordinaryPlacement(ordinaryPathA) != plainA {
		t.Fatal("adding a release ID without changing album scope detached the old track")
	}
	albumTitle = "Retagged Album"
	writeTrack(ordinaryA)
	if _, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil); err != nil {
		t.Fatal(err)
	}
	retagged := ordinaryPlacement(ordinaryPathA)
	if retagged.release == plainA.release || retagged.asset != plainA.asset || retagged.recording != plainA.recording ||
		ordinaryPlacement(ordinaryPathB) != plainB {
		t.Fatal("ordinary album retag failed to separate only the changed track while keeping its identities")
	}
	moveDir := filepath.Join(directory, "Other Folder")
	if err = os.Mkdir(moveDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(filepath.Join(albumFolder, ordinaryB.filename), filepath.Join(moveDir, ordinaryB.filename)); err != nil {
		t.Fatal(err)
	}
	report, err = s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil)
	if err != nil || report["moved"] != 1 {
		t.Fatalf("ordinary folder move: %v, %v", report, err)
	}
	moved := ordinaryPlacement("Other Folder/" + ordinaryB.filename)
	if moved.release == plainB.release || moved.asset != plainB.asset || moved.recording != plainB.recording {
		t.Fatal("ordinary folder move failed to preserve asset and recording identities while changing album")
	}
}

func TestLocalAlbumEditionKeyAcceptsOnlyUnambiguousCanonicalTags(t *testing.T) {
	const first = "00000000-0000-4000-8000-0000000002a1"
	const second = "00000000-0000-4000-8000-000000000202"
	group := func(relative string, values any) string {
		t.Helper()
		key, err := scanLocalGroup(relative, map[string]any{"album": "Album", "musicbrainz_release_id": values})
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	base := "Outer/Album/CD1/track.wav"
	legacy := group(base, nil)
	edition := group(base, []string{first})
	if edition == legacy || edition == group(base, []string{second}) {
		t.Fatal("valid edition evidence did not distinguish the grouping key")
	}
	if edition != group("Outer/Album/CD2/track.wav", []any{strings.ToUpper(first), first}) {
		t.Fatal("matching tagged CDs or case variants did not share the named album")
	}
	if edition == group("Different/Album/CD1/track.wav", []string{first}) {
		t.Fatal("edition key merged independent album folders")
	}
	for _, values := range [][]string{{first, second}, {first, "invalid"}, {strings.ReplaceAll(first, "-", "")}, {"00000000-0000-0000-0000-000000000000"}} {
		if group(base, values) != legacy {
			t.Fatal("invalid or conflicting values qualified as edition evidence")
		}
	}
	tags, err := scanLocalNormalize(base, "Root", &scanLocalRawTags{values: map[string][]string{
		"album": {"Album"}, "MusicBrainz_AlbumID": {first},
		"TXXX:MusicBrainz Album Id": {second}, "MUSICBRAINZ_ALBUMID": {strings.ToUpper(first)},
	}}, scanNormalizeTestTechnical())
	if err != nil || scanLocalMusicBrainzReleaseID(tags["musicbrainz_release_id"]) != "" {
		t.Fatalf("conflicting raw aliases did not remain ambiguous: %v", err)
	}
}
