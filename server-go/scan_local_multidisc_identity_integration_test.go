//go:build linux || windows

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type compilationCoreProcess struct {
	origin string
	client *http.Client
	pid    int
	stop   func() error
}

// The desktop child uses the standalone server and communicates its ephemeral
// loopback port on stdout. Closing stdin runs its production shutdown path.
func startCompilationCoreProcess(t *testing.T, ctx context.Context, pool *pgxpool.Pool, binary, music, token string) compilationCoreProcess {
	t.Helper()
	config := pool.Config().ConnConfig
	if !strings.HasPrefix(config.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable PostgreSQL for the standalone child")
	}
	dsn, err := url.Parse(config.ConnString())
	if err != nil {
		t.Fatal("invalid disposable database URL")
	}
	query := dsn.Query()
	query.Set("search_path", config.RuntimeParams["search_path"])
	dsn.RawQuery = query.Encode()
	executable, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	roots, err := json.Marshal([]string{music})
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, executable, "-standalone", "-desktop")
	command.Dir = scratch
	command.Env = []string{
		"MUSIC_DATABASE_URL=" + dsn.String(), "MUSIC_CORE_TOKEN=" + token, "MUSIC_ALLOWED_ROOTS=" + string(roots),
		"MUSIC_CONTROLLER_DIR=" + scratch, "MUSIC_TRANSCODE_CACHE_DIR=" + filepath.Join(scratch, "transcodes"),
		"MUSIC_ARTWORK_CACHE_DIR=" + filepath.Join(scratch, "artwork"), "MUSIC_ARTWORK_PRECACHE=false",
		"MUSIC_SCAN_INTERVAL_SECONDS=0", "MUSIC_SCAN_ON_STARTUP=false",
	}
	for _, key := range []string{"PATH", "SYSTEMROOT", "WINDIR", "TMPDIR", "TEMP", "TMP", "LD_LIBRARY_PATH"} {
		if value, found := os.LookupEnv(key); found {
			command.Env = append(command.Env, key+"="+value)
		}
	}
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	command.Stderr = io.Discard
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	exit := make(chan error, 1)
	go func() { exit <- command.Wait() }()
	var stopping sync.Once
	var stopErr error
	stop := func() error {
		stopping.Do(func() {
			_ = stdin.Close()
			select {
			case stopErr = <-exit:
			case <-time.After(5 * time.Second):
				_ = command.Process.Kill()
				<-exit
				stopErr = fmt.Errorf("standalone child did not stop on stdin EOF")
			}
		})
		return stopErr
	}
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Errorf("standalone child stop: %v", err)
		}
	})
	ready := make(chan int, 1)
	go func() {
		var item struct {
			Port int `json:"port"`
		}
		_ = json.NewDecoder(io.LimitReader(stdout, 4096)).Decode(&item)
		ready <- item.Port
	}()
	var port int
	select {
	case port = <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("standalone child did not report readiness")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if port < 1 || port > 65535 {
		t.Fatal("invalid standalone readiness response")
	}
	return compilationCoreProcess{
		origin: fmt.Sprintf("http://127.0.0.1:%d", port),
		client: &http.Client{Timeout: 12 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		pid: command.Process.Pid, stop: stop,
	}
}

func compilationCoreHTTP(t *testing.T, process compilationCoreProcess, method, path, auth string, body any, status int) map[string]any {
	t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	request, err := http.NewRequest(method, process.origin+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", auth)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := process.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var value map[string]any
	raw, err := io.ReadAll(io.LimitReader(response.Body, (2<<20)+1))
	if err != nil || response.StatusCode != status || len(raw) > 2<<20 || tracksDecode(raw, &value) != nil {
		t.Fatalf("standalone %s %s: HTTP %d, expected %d", method, path, response.StatusCode, status)
	}
	return value
}

func TestLocalScanCompilationDiscsAndEditionStatePostgres(t *testing.T) {
	worker := os.Getenv("MUSIC_GO_METADATA_WORKER_BINARY")
	if worker == "" {
		t.Skip("requires the actual built Go CLI metadata worker")
	}
	ctx, pool := bootstrapPostgresFixture(t)
	if err := initializeStandaloneDatabase(ctx, pool); err != nil {
		t.Fatal(err)
	}
	root, directory := scanIntegrationRoot(t)
	const library = "00000000-0000-4000-8000-000000000362"
	const first = "00000000-0000-4000-8000-000000000363"
	const second = "00000000-0000-4000-8000-000000000364"
	const album = "Synthetic Compilation"
	const sameName = "Synthetic Shared Name"
	const creditedGroup = "Synthetic Group feat. Ensemble, Inc."
	const firstArtist = "00000000-0000-4000-8000-000000000367"
	const secondArtist = "00000000-0000-4000-8000-000000000368"
	const groupArtist = "00000000-0000-4000-8000-000000000369"
	const composer = "00000000-0000-4000-8000-000000000370"
	const token = "synthetic-compilation-authorized-owner"
	const auth = "Bearer " + token
	scanJobsSQL(t, ctx, pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report)
VALUES($1,'Synthetic',$2,$3,'not_scanned','{}')`, library, directory, root.identity)

	type taggedTrack struct {
		relative, title, artist, disc, number string
		releases, structured, artistIDs       []string
	}
	tracks := []taggedTrack{
		{album + "/CD1/first.wav", "Synthetic Intro", sameName, "1/2", "1", []string{first},
			[]string{sameName, creditedGroup}, []string{firstArtist, groupArtist}},
		{album + "/CD2/second.wav", "Synthetic Finale", sameName, "2/2", "1", []string{strings.ToUpper(first)},
			[]string{sameName}, []string{secondArtist}},
		{album + "/CD1/reissue.wav", "Synthetic Reissue", "Synthetic First Alias", "1/2", "1", []string{second},
			[]string{"Synthetic First Alias"}, []string{firstArtist}},
		{album + "/CD1/ambiguous.wav", "Synthetic Ambiguous", "Synthetic Soloist C", "1/2", "2", []string{first, second}, nil, nil},
		{album + "/CD2/malformed.wav", "Synthetic Malformed", "Synthetic Soloist D", "2/2", "2", []string{"not-a-release-id"}, nil, nil},
	}

	writeTrack := func(track taggedTrack) {
		t.Helper()
		filename := filepath.Join(directory, filepath.FromSlash(track.relative))
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		transcodeWriteWAV(t, filename)
		wav, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		frames := [][]byte{
			scanID3TestFrame(4, "TIT2", 0, []byte("\x03"+track.title)),
			scanID3TestFrame(4, "TALB", 0, []byte("\x03"+album)),
			scanID3TestFrame(4, "TPE1", 0, []byte("\x03"+track.artist)),
			scanID3TestFrame(4, "TPE2", 0, []byte("\x03Various Artists")),
			scanID3TestFrame(4, "TCMP", 0, []byte("\x031")),
			scanID3TestFrame(4, "TPOS", 0, []byte("\x03"+track.disc)),
			scanID3TestFrame(4, "TRCK", 0, []byte("\x03"+track.number)),
			scanID3TestFrame(4, "TXXX", 0, []byte("\x03MusicBrainz Album Id\x00"+strings.Join(track.releases, "\x00"))),
		}
		if len(track.structured) > 0 {
			frames = append(frames,
				scanID3TestFrame(4, "TXXX", 0, []byte("\x03ARTISTS\x00"+strings.Join(track.structured, "\x00"))),
				scanID3TestFrame(4, "TXXX", 0, []byte("\x03MusicBrainz Artist Id\x00"+strings.Join(track.artistIDs, "\x00"))))
		}
		if track.artist == sameName && track.disc == "1/2" {
			frames = append(frames,
				scanID3TestFrame(4, "TCOM", 0, []byte("\x03Synthetic Composer")),
				scanID3TestFrame(4, "TXXX", 0, []byte("\x03MusicBrainz Composer Id\x00"+composer)))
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

	start := func() compilationCoreProcess {
		t.Helper()
		process := startCompilationCoreProcess(t, ctx, pool, worker, directory, token)
		if health := compilationCoreHTTP(t, process, http.MethodGet, "/health", auth, nil, 200); health["python_fallback"] != false {
			t.Fatal("expected the standalone Core without Python fallback")
		}
		return process
	}
	scan := func(process compilationCoreProcess) map[string]any {
		t.Helper()
		return compilationCoreHTTP(t, process, http.MethodPost, "/api/libraries/"+library+"/scan", auth, nil, 200)
	}
	s := start()
	report := scan(s)
	if report["status"] != "complete" || playbackInteger(report["added"]) != int64(len(tracks)) {
		t.Fatalf("initial real-worker scan: %v", report)
	}

	type placement struct{ asset, recording, release, grouping string }
	readPlacements := func() [5]placement {
		t.Helper()
		var rows [5]placement
		for i, track := range tracks {
			dest := &rows[i]
			var title, disc, mainArtist, albumArtist string
			var releaseIDs []string
			err := pool.QueryRow(ctx, `
SELECT f.id,rt.recording_id,rt.release_id,r.grouping_key,
 f.tags->>'title',f.tags->>'disc_number',f.tags->'artist'->>0,f.tags->'album_artist'->>0,
 f.tags->'musicbrainz_release_id'
FROM file_assets f JOIN release_tracks rt ON rt.id=f.release_track_id JOIN releases r ON r.id=rt.release_id
WHERE f.library_id=$1 AND f.relative_path=$2 AND f.status='available'`, library, track.relative).
				Scan(&dest.asset, &dest.recording, &dest.release, &dest.grouping, &title, &disc, &mainArtist, &albumArtist, &releaseIDs)
			if err != nil || title != track.title || disc != track.disc[:1] || mainArtist != track.artist || albumArtist != "Various Artists" {
				t.Fatalf("synthetic track %d normalized tag mismatch (disc=%q, artist=%q, albumArtist=%q): %v", i, disc, mainArtist, albumArtist, err)
			}
			wantIDs := append([]string(nil), track.releases...)
			sort.Strings(wantIDs)
			sort.Strings(releaseIDs)
			if !reflect.DeepEqual(releaseIDs, wantIDs) {
				t.Fatalf("synthetic track %d lost release tag evidence: got %q want %q", i, releaseIDs, wantIDs)
			}
		}
		return rows
	}
	original := readPlacements()
	if original[0].release != original[1].release || original[0].recording == original[1].recording {
		t.Fatal("discs with distinct track artists did not share their compilation album")
	}
	if original[0].release == original[2].release {
		t.Fatal("same-title alternate edition merged into the compilation")
	}
	for _, row := range original[3:] {
		if row.release == original[0].release || row.release == original[2].release || strings.HasPrefix(row.grouping, scanLocalEditionGroupPrefix) {
			t.Fatal("ambiguous or malformed tag was promoted to a named edition")
		}
	}
	if original[3].release != original[4].release {
		t.Fatal("ambiguous tracks did not follow ordinary album grouping")
	}

	type artistEvidence struct{ name, role, mbid string }
	readFileCredits := func(assetID string) []artistEvidence {
		t.Helper()
		var raw []byte
		if err := pool.QueryRow(ctx, "SELECT file_credits FROM artist_indexes WHERE asset_id=$1", assetID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var data struct {
			Credits []struct {
				Name string `json:"name"`
				Role string `json:"role"`
				MBID string `json:"musicbrainz_id"`
			} `json:"credits"`
		}
		if err := tracksDecode(raw, &data); err != nil {
			t.Fatal(err)
		}
		credits := make([]artistEvidence, 0, len(data.Credits))
		for _, value := range data.Credits {
			credits = append(credits, artistEvidence{value.Name, value.Role, value.MBID})
		}
		return credits
	}
	firstFile := []artistEvidence{
		{sameName, "primary", firstArtist}, {creditedGroup, "primary", groupArtist},
		{"Various Artists", "album", ""}, {"Synthetic Composer", "composer", composer},
	}
	secondFile := []artistEvidence{{sameName, "primary", secondArtist}, {"Various Artists", "album", ""}}
	readArtistIdentity := func(assetID, mbid string) string {
		t.Helper()
		var id string
		err := pool.QueryRow(ctx, `SELECT ta.artist_id FROM track_artists ta JOIN artists a ON a.id=ta.artist_id
 WHERE ta.asset_id=$1 AND ta.role='primary' AND a.musicbrainz_id=$2`, assetID, mbid).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	assertArtistEvidence := func() {
		t.Helper()
		if actual := readFileCredits(original[0].asset); !reflect.DeepEqual(actual, firstFile) {
			t.Fatalf("literal group, first homonym or composer file evidence changed: %v", actual)
		}
		if actual := readFileCredits(original[1].asset); !reflect.DeepEqual(actual, secondFile) {
			t.Fatalf("second homonym's distinct file evidence changed: %v", actual)
		}
	}
	assertArtistEvidence()
	firstIdentity := readArtistIdentity(original[0].asset, firstArtist)
	secondIdentity := readArtistIdentity(original[1].asset, secondArtist)
	if firstIdentity == secondIdentity || readArtistIdentity(original[2].asset, firstArtist) != firstIdentity {
		t.Fatal("same-name artists merged or the same MBID alias split across editions")
	}

	discPath := "/api/browse/collections/album/" + original[0].release + "?disc_number=2"
	discPage := compilationCoreHTTP(t, s, http.MethodGet, discPath+"&offset=0&limit=1", auth, nil, 200)
	items := artistArray(discPage["items"])
	if playbackInteger(discPage["disc_number"]) != 2 || playbackInteger(discPage["total"]) != 1 ||
		len(items) != 1 || items[0].(map[string]any)["id"] != original[1].asset {
		t.Fatal("disc page selected another disc or edition")
	}
	discEnd := compilationCoreHTTP(t, s, http.MethodGet, discPath+"&offset=1&limit=1", auth, nil, 200)
	if len(artistArray(discEnd["items"])) != 0 {
		t.Fatal("disc pagination spilled into another edition")
	}

	asset := original[0].asset
	artistPath := "/api/assets/" + asset + "/artists"
	prefsPath := "/api/assets/" + asset + "/preferences"
	albumPath := "/api/browse/albums/" + original[0].release + "/preferences"
	prior := compilationCoreHTTP(t, s, "GET", artistPath, auth, nil, 200)
	manual := compilationCoreHTTP(t, s, "PUT", artistPath, auth, map[string]any{"expected_version": prior["version"], "credits": []map[string]any{{"name": "Synthetic Curated Soloist", "role": "primary"}}}, 200)
	compilationCoreHTTP(t, s, "PATCH", prefsPath, auth, map[string]any{"expected_version": 0, "favorite": true}, 200)
	compilationCoreHTTP(t, s, "PATCH", albumPath, auth, map[string]any{"expected_version": 0, "favorite": true}, 200)
	list := compilationCoreHTTP(t, s, "POST", "/api/playlists", auth, map[string]any{"name": "Synthetic compilation picks", "kind": "STATIC", "entries": []string{asset, asset, original[1].asset}}, 201)
	listPath := "/api/playlists/" + list["id"].(string)
	session := compilationCoreHTTP(t, s, "POST", "/api/playback/sessions", auth, map[string]any{
		"id": "00000000-0000-4000-8000-000000000366", "name": "Synthetic compilation queue",
	}, 201)
	sessionPath := "/api/playback/sessions/" + session["id"].(string)
	command := "00000000-0000-4000-8000-000000000365"
	compilationCoreHTTP(t, s, "POST", sessionPath+"/commands", auth, map[string]any{"command_id": command, "expected_version": session["version"], "action": "replace", "source": map[string]any{"asset_ids": []string{asset, asset, original[1].asset}}}, 200)
	queueIdentity := func(server compilationCoreProcess) [][2]string {
		t.Helper()
		view := compilationCoreHTTP(t, server, "GET", sessionPath, auth, nil, 200)
		entries := view["queue"].([]any)
		var ids [][2]string
		for _, value := range entries {
			entry := value.(map[string]any)
			ids = append(ids, [2]string{entry["id"].(string), entry["asset_id"].(string)})
		}
		return ids
	}
	queue := queueIdentity(s)
	if len(queue) != 3 || queue[0][0] == queue[1][0] || queue[0][1] != asset || queue[1][1] != asset || queue[2][1] != original[1].asset {
		t.Fatal("synthetic queue did not retain two distinct occurrences of the same asset")
	}
	assertSavedState := func(server compilationCoreProcess) {
		t.Helper()
		if readPlacements() != original {
			t.Fatal("asset, recording, or album identity changed")
		}
		for _, track := range original {
			album := compilationCoreHTTP(t, server, http.MethodGet, "/api/assets/"+track.asset+"/album-identity", auth, nil, 200)
			if album["release_id"] != track.release {
				t.Fatal("HTTP album link changed")
			}
		}
		assertArtistEvidence()
		if readArtistIdentity(original[1].asset, secondArtist) != secondIdentity ||
			readArtistIdentity(original[2].asset, firstArtist) != firstIdentity {
			t.Fatal("homonym or alias links changed after editing another track")
		}
		edit := compilationCoreHTTP(t, server, "GET", artistPath, auth, nil, 200)
		if edit["manual"] != true || !reflect.DeepEqual(edit["artist_credits"], manual["artist_credits"]) {
			t.Fatal("manual artist edit changed")
		}
		for _, path := range []string{prefsPath, albumPath} {
			if state := compilationCoreHTTP(t, server, "GET", path, auth, nil, 200); state["favorite"] != true {
				t.Fatal("favorite was lost")
			}
		}
		if saved := compilationCoreHTTP(t, server, "GET", listPath, auth, nil, 200); !reflect.DeepEqual(saved["entries"], list["entries"]) {
			t.Fatal("static playlist changed")
		}
		if !reflect.DeepEqual(queueIdentity(server), queue) {
			t.Fatal("queue occurrences changed")
		}
	}
	assertSavedState(s)
	tracks[0].title = "Synthetic Intro Retagged"
	writeTrack(tracks[0])
	report = scan(s)
	if report["status"] != "complete" || playbackInteger(report["updated"]) != 1 ||
		playbackInteger(report["unchanged"]) != int64(len(tracks)-1) {
		t.Fatalf("retagged real-worker rescan: %v", report)
	}
	assertSavedState(s)
	if err := s.stop(); err != nil {
		t.Fatal(err)
	}
	restarted := start()
	if restarted.pid == s.pid {
		t.Fatal("expected another standalone process")
	}
	assertSavedState(restarted)
	report = scan(restarted)
	if report["status"] != "complete" || playbackInteger(report["unchanged"]) != int64(len(tracks)) {
		t.Fatalf("post-restart scan: %v", report)
	}
	assertSavedState(restarted)
}
