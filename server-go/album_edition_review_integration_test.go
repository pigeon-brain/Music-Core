//go:build linux || windows

package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestAlbumEditionReviewPostgresPreservesExplicitCorrection(t *testing.T) {
	binaryPath := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if binaryPath == "" {
		t.Skip("requires the actual built Go CLI worker")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	const library = "00000000-0000-4000-8000-000000000237"
	const original = "00000000-0000-4000-8000-000000000238"
	const firstEdition = "00000000-0000-4000-8000-000000000239"
	const secondEdition = "00000000-0000-4000-8000-000000000240"
	const token = "synthetic-edition-review-admin"
	const admin = "Bearer " + token
	const readToken = "synthetic-edition-review-reader"
	reader := sha256.Sum256([]byte(readToken))
	s := newServer(pool, token, nil)
	s.metadata = newScanLocalMetadataRuntime(ctx, binaryPath)
	t.Cleanup(s.metadata.close)
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
VALUES($1,'Synthetic',$2,$3,'not_scanned','{}')`, library, directory, root.identity)
	scanJobsSQL(t, ctx, pool, `INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked)
VALUES('synthetic-edition-review-token','synthetic-reader',$1,$2::json,false)`, hex.EncodeToString(reader[:]), `["`+library+`"]`)

	writeTrack := func(file, title, album, edition, disc, artist string) {
		t.Helper()
		filename := filepath.Join(directory, file)
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		transcodeWriteWAV(t, filename)
		wav, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		tag := scanID3TestTag(4, 0,
			scanID3TestFrame(4, "TIT2", 0, []byte("\x03"+title)),
			scanID3TestFrame(4, "TALB", 0, []byte("\x03"+album)),
			scanID3TestFrame(4, "TPE1", 0, []byte("\x03"+artist)),
			scanID3TestFrame(4, "TPE2", 0, []byte("\x03Various Artists")),
			scanID3TestFrame(4, "TPOS", 0, []byte("\x03"+disc)),
			scanID3TestFrame(4, "TRCK", 0, []byte("\x031")),
			scanID3TestFrame(4, "TXXX", 0, []byte("\x03MusicBrainz Album Id\x00"+edition)),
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
	const first = "Synthetic Album/CD1/one.wav"
	const second = "Synthetic Album/CD2/two.wav"
	const third = "Synthetic Album/CD1/three.wav"
	writeTrack(first, "Synthetic One", "Synthetic Album", firstEdition, "1", "Synthetic Artist A")
	writeTrack(second, "Synthetic Two", "Synthetic Album", firstEdition, "2", "Synthetic Artist B")
	writeTrack(third, "Synthetic Three", "Synthetic Album", secondEdition, "1", "Synthetic Artist C")
	if report, err := s.scanLocalLibrary(ctx, library, "", scanOperation{}, nil); err != nil || report["added"] != 3 {
		t.Fatalf("initial synthetic scan: %v, %v", report, err)
	}
	type placement struct{ asset, track, recording, release string }
	read := func(file string) placement {
		t.Helper()
		var result placement
		err := pool.QueryRow(ctx, `SELECT f.id,t.id,t.recording_id,t.release_id FROM file_assets f
JOIN release_tracks t ON t.id=f.release_track_id WHERE f.library_id=$1 AND f.relative_path=$2`, library, file).
			Scan(&result.asset, &result.track, &result.recording, &result.release)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	p1, p2, p3 := read(first), read(second), read(third)
	if p1.release != p2.release || p1.release == p3.release {
		t.Fatal("synthetic precondition: same release grouped across discs and distinct release separate")
	}

	// Recreate an older mixed release, including state belonging to two users.
	scanJobsSQL(t, ctx, pool, `INSERT INTO releases(id,library_id,grouping_key,title)
VALUES($1,$2,'synthetic-legacy-edition','Synthetic Album')`, original, library)
	scanJobsSQL(t, ctx, pool, `UPDATE release_tracks SET release_id=$1 WHERE id=ANY($2::varchar[])`, original, []string{p1.track, p2.track, p3.track})
	scanJobsSQL(t, ctx, pool, `DELETE FROM releases WHERE id=ANY($1::varchar[])`, []string{p1.release, p3.release})
	p1.release, p2.release, p3.release = original, original, original
	scanJobsSQL(t, ctx, pool, `INSERT INTO album_user_state(user_id,release_id,"values",version)
VALUES('synthetic-state-owner',$1,'{"favorite":true}',3),('synthetic-state-reader',$1,'{"rating":4}',5)`, original)
	scanJobsSQL(t, ctx, pool, `INSERT INTO artwork_states(user_id,release_id,hidden,version) VALUES('synthetic-state-owner',$1,true,4)`, original)
	scanJobsSQL(t, ctx, pool, `INSERT INTO artwork_overrides(user_id,release_id,data,digest) VALUES('synthetic-state-owner',$1,$2,'synthetic-cover')`, original, []byte("synthetic cover"))
	scanJobsSQL(t, ctx, pool, `INSERT INTO core_user_state(user_id,recording_id,"values",version) VALUES('synthetic-state-owner',$1,'{"favorite":true}',2)`, p1.recording)
	scanJobsSQL(t, ctx, pool, `INSERT INTO playlists(id,owner_id,name,kind,entries,sort_by,"limit",version)
VALUES('synthetic-edition-playlist','synthetic-state-owner','Synthetic','static',json_build_array($1::varchar),'title',10,1)`, p1.asset)
	const session = "00000000-0000-4000-8000-000000000241"
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	row := playbackNewRow(session, "synthetic-state-owner", "Synthetic queue", "synthetic-edition-session", time.Now())
	row["queue"] = []map[string]any{{"id": "first-occurrence", "asset_id": p1.asset}, {"id": "second-occurrence", "asset_id": p1.asset}}
	row["current_entry_id"], row["desired_position"] = "second-occurrence", 0.4
	if err = playbackInsertSession(ctx, tx, row); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	snapshot := func() []string {
		t.Helper()
		var state []string
		query := `SELECT row_to_json(x)::text FROM %s x ORDER BY row_to_json(x)::text`
		for _, table := range []string{"release_tracks", "album_user_state", "artwork_states", "artwork_overrides", "core_user_state", "playlists", "file_assets", "track_artists"} {
			rows, err := pool.Query(ctx, fmt.Sprintf(query, table))
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var value string
				if err = rows.Scan(&value); err != nil {
					rows.Close()
					t.Fatal(err)
				}
				state = append(state, value)
			}
			if err = rows.Err(); err != nil {
				t.Fatal(err)
			}
		}
		return state
	}

	route := "/api/assets/" + p1.asset + "/album-edition-"
	artistEditHTTP(t, s, http.MethodGet, route+"preview", "", nil, 401)
	artistEditHTTP(t, s, http.MethodGet, route+"preview", "Bearer "+readToken, nil, 403)
	scanJobsSQL(t, ctx, pool, `UPDATE file_assets SET tags=jsonb_set(tags,'{musicbrainz_release_id}','[]'::jsonb) WHERE id=$1`, p2.asset)
	blocked := artistEditHTTP(t, s, http.MethodGet, route+"preview", admin, nil, 200)
	if blocked["status"] != "blocked" || !reflect.DeepEqual(blocked["block_reasons"], []any{"unresolved_release_id"}) {
		t.Fatal("ambiguous legacy release should be blocked", blocked)
	}
	scanJobsSQL(t, ctx, pool, `UPDATE file_assets SET tags=jsonb_set(tags,'{musicbrainz_release_id}',jsonb_build_array($2::varchar)) WHERE id=$1`, p2.asset, firstEdition)

	review := artistEditHTTP(t, s, http.MethodGet, route+"preview", admin, nil, 200)
	if review["release_id"] != original || review["status"] != "ready" || review["total"] != json.Number("3") ||
		review["track_count"] != json.Number("3") || len(review["groups"].([]any)) != 2 {
		t.Fatal(review)
	}
	impact := review["impact"].(map[string]any)
	if impact["album_preference_rows"] != json.Number("2") || impact["artwork_state_rows"] != json.Number("1") ||
		impact["artwork_override_rows"] != json.Number("1") {
		t.Fatal(impact)
	}
	revision := review["preview_revision"].(string)
	paged := artistEditHTTP(t, s, http.MethodGet, route+"preview?offset=2&preview_revision="+revision, admin, nil, 200)
	if len(paged["items"].([]any)) != 1 || paged["preview_revision"] != revision {
		t.Fatal(paged)
	}
	input := map[string]any{"preview_revision": revision, "keep_musicbrainz_release_id": secondEdition, "acknowledge_shared_state": false}
	before := snapshot()
	artistEditHTTP(t, s, http.MethodPost, route+"apply", admin, input, 422)
	if !reflect.DeepEqual(before, snapshot()) {
		t.Fatal("unacknowledged apply wrote data")
	}
	input["acknowledge_shared_state"] = true
	scanJobsSQL(t, ctx, pool, `UPDATE album_user_state SET version=version+1 WHERE release_id=$1 AND user_id='synthetic-state-reader'`, original)
	before = snapshot()
	artistEditHTTP(t, s, http.MethodPost, route+"apply", admin, input, 409)
	artistEditHTTP(t, s, http.MethodGet, route+"preview?offset=2&preview_revision="+revision, admin, nil, 409)
	if !reflect.DeepEqual(before, snapshot()) {
		t.Fatal("stale apply wrote data")
	}
	review = artistEditHTTP(t, s, http.MethodGet, route+"preview", admin, nil, 200)
	input["preview_revision"] = review["preview_revision"]

	// Publish a scanner-shaped change while apply is waiting for the library.
	scanning, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer scanning.Rollback(ctx)
	if _, err = scanning.Exec(ctx, `UPDATE libraries SET catalog_revision=catalog_revision+1 WHERE id=$1`, library); err != nil {
		t.Fatal(err)
	}
	if _, err = scanning.Exec(ctx, `UPDATE file_assets SET status='missing' WHERE id=$1`, p3.asset); err != nil {
		t.Fatal(err)
	}
	race := make(chan error, 1)
	go func() {
		_, applyErr := s.albumEditionReview(ctx, admin, p1.asset, 0, "", &albumEditionInput{
			Revision: review["preview_revision"].(string), Keep: secondEdition, Acknowledge: true,
		})
		race <- applyErr
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting bool
		err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
 WHERE datname=current_database() AND wait_event_type='Lock'
 AND query LIKE '%FROM libraries l WHERE id=$1 FOR UPDATE OF l%')`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("edition apply did not wait for scan publication")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err = scanning.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-race; err == nil {
		t.Fatal("stale edition correction committed after scan publication")
	}
	var conflict *coreHTTPError
	if !errors.As(err, &conflict) || conflict.Status != 409 || read(first) != p1 || read(second) != p2 || read(third) != p3 {
		t.Fatalf("scan race did not preserve existing track placements: %v", err)
	}
	scanJobsSQL(t, ctx, pool, `UPDATE file_assets SET status='available' WHERE id=$1`, p3.asset)
	review = artistEditHTTP(t, s, http.MethodGet, route+"preview", admin, nil, 200)
	input["preview_revision"] = review["preview_revision"]
	result := artistEditHTTP(t, s, http.MethodPost, route+"apply", admin, input, 200)
	if result["release_id"] != original {
		t.Fatal(result)
	}
	for _, raw := range result["groups"].([]any) {
		group := raw.(map[string]any)
		if group["musicbrainz_release_id"] == firstEdition {
			p1.release = group["release_id"].(string)
			p2.release = p1.release
		}
	}
	if p1.release == original {
		t.Fatal("unselected edition should move")
	}
	artistEditHTTP(t, s, http.MethodPost, route+"apply", admin, input, 409)

	// A fresh server reads the durable split. Change one title so the scan
	// goes through the normal album reassignment and reconciliation paths.
	restarted := newServer(pool, token, nil)
	restarted.metadata = newScanLocalMetadataRuntime(ctx, binaryPath)
	t.Cleanup(restarted.metadata.close)
	const fourth = "Synthetic Album/CD2/four.wav"
	const foreign = "Different Scope/Synthetic Album/foreign.wav"
	writeTrack(fourth, "Synthetic Four", "Synthetic Album", secondEdition, "2", "Synthetic Artist C")
	writeTrack(foreign, "Synthetic Foreign", "Synthetic Album", secondEdition, "1", "Synthetic Artist C")
	if report, e := restarted.scanLocalLibrary(ctx, library, "", scanOperation{}, nil); e != nil || report["added"] != 2 {
		t.Fatalf("re-scan new files after correction: %v, %v", report, e)
	}
	if read(fourth).release != original || read(foreign).release == original {
		t.Fatal("new files did not respect the exact scope of a manual edition")
	}

	// Two manually pinned albums at the same exact scope are ambiguous.
	const anotherManual = "00000000-0000-4000-8000-000000000243"
	scope := scanLocalAlbumScope(third, "Synthetic Album")
	scanJobsSQL(t, ctx, pool, `INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,$3,'Synthetic Album')`,
		anotherManual, library, manualAlbumEditionKey(map[string]bool{scope: true}, secondEdition, anotherManual))
	const ambiguous = "Synthetic Album/CD1/ambiguous.wav"
	writeTrack(ambiguous, "Synthetic Ambiguous", "Synthetic Album", secondEdition, "1", "Synthetic Artist C")
	if report, e := restarted.scanLocalLibrary(ctx, library, "", scanOperation{}, nil); e != nil || report["added"] != 1 {
		t.Fatalf("re-scan with multiple manual anchors: %v, %v", report, e)
	}
	if placement := read(ambiguous); placement.release == original || placement.release == anotherManual {
		t.Fatal("scanner picked between ambiguous manual edition anchors")
	}

	writeTrack(first, "Synthetic Retagged", "Synthetic Other Title", firstEdition, "1", "Synthetic Artist A")
	stamp := time.Unix(1_000_000, 0)
	if err = os.Chtimes(filepath.Join(directory, first), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if report, e := restarted.scanLocalLibrary(ctx, library, "", scanOperation{}, nil); e != nil || report["updated"] != 1 {
		t.Fatalf("rescan after restart: %v, %v", report, e)
	}
	if read(first) != p1 || read(second) != p2 || read(third) != p3 {
		t.Fatal("apply/rescan changed asset, track, recording, or retained release binding")
	}
	after := artistEditHTTP(t, restarted, http.MethodGet, route+"preview", admin, nil, 200)
	if after["status"] != "not_mixed" || after["release_id"] != p1.release {
		t.Fatal(after)
	}

	// A later retag can provide a new conflicting edition. The scanner must
	// keep both reviewed release boundaries, and the admin can review again.
	writeTrack(second, "Synthetic Two", "Synthetic Album", secondEdition, "2", "Synthetic Artist B")
	if err = os.Chtimes(filepath.Join(directory, second), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if report, e := restarted.scanLocalLibrary(ctx, library, "", scanOperation{}, nil); e != nil || report["updated"] != 1 {
		t.Fatalf("edition changed on one track: %v, %v", report, e)
	}
	if read(second) != p2 || read(third) != p3 {
		t.Fatal("later matching tags caused an automatic merge across manual album boundaries")
	}
	newReview := artistEditHTTP(t, restarted, http.MethodGet, route+"preview", admin, nil, 200)
	if newReview["status"] != "ready" || len(newReview["groups"].([]any)) != 2 {
		t.Fatal("existing manual placement prevented another explicit review", newReview)
	}

	var safe bool
	err = pool.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM album_user_state WHERE release_id=$1)=2
 AND (SELECT count(*) FROM album_user_state)=2
 AND EXISTS(SELECT 1 FROM artwork_states WHERE release_id=$1 AND hidden AND version=4)
 AND EXISTS(SELECT 1 FROM artwork_overrides WHERE release_id=$1 AND data=$2 AND digest='synthetic-cover')
 AND EXISTS(SELECT 1 FROM core_user_state WHERE recording_id=$3 AND "values"->>'favorite'='true' AND version=2)
 AND EXISTS(SELECT 1 FROM playlists WHERE id='synthetic-edition-playlist' AND entries->>0=$4 AND version=1)
 AND EXISTS(SELECT 1 FROM playback_sessions WHERE id=$5 AND queue_version>1 AND json_array_length(queue)=2
   AND queue->0->>'id'='first-occurrence' AND queue->1->>'id'='second-occurrence'
   AND queue->0->>'asset_id'=$4 AND queue->1->>'asset_id'=$4
   AND current_entry_id='second-occurrence' AND desired_position=0.4)`,
		original, []byte("synthetic cover"), p1.recording, p1.asset, session).Scan(&safe)
	if err != nil || !safe {
		t.Fatalf("personal data was moved, copied, or changed: %v", err)
	}
}
