package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fernet/fernet-go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/image/webp"
)

const artworkStorageFixtureSQL = `
CREATE TEMP TABLE libraries(id varchar PRIMARY KEY,root text,root_identity text,status varchar) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE release_tracks(id varchar PRIMARY KEY,release_id varchar,recording_id varchar) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE file_assets(id varchar PRIMARY KEY,library_id varchar,relative_path text,size varchar,mtime_ns varchar,content_hash varchar,status varchar,tags jsonb,release_track_id varchar) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE api_tokens(digest varchar PRIMARY KEY,user_id varchar,library_ids json,revoked boolean) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE remote_assets(asset_id varchar PRIMARY KEY,source_id varchar,external_id varchar,revision varchar,cover_id text) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE remote_sources(library_id varchar PRIMARY KEY,kind varchar,url text,username varchar,credential text,enabled boolean,generation integer) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE remote_originals(asset_id varchar PRIMARY KEY,source_revision varchar,source_generation integer,sha256 varchar,size bigint,verified_at double precision) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE artwork_states(user_id varchar,release_id varchar,hidden boolean NOT NULL,version integer NOT NULL,PRIMARY KEY(user_id,release_id)) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE artwork_overrides(user_id varchar,release_id varchar,data bytea NOT NULL,digest varchar NOT NULL,PRIMARY KEY(user_id,release_id)) ON COMMIT PRESERVE ROWS;
`

// Record SQL text, never arguments (credentials, paths and token digests).
// This verifies that state queries return metadata while custom bytea payloads
// are retrieved only by the explicit cache-miss helper.
type artworkStorageTracer struct {
	mu      sync.Mutex
	queries []string
}

func (trace *artworkStorageTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	trace.mu.Lock()
	trace.queries = append(trace.queries, data.SQL)
	trace.mu.Unlock()
	return ctx
}

func (*artworkStorageTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (trace *artworkStorageTracer) customReads() int {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	count := 0
	for _, query := range trace.queries {
		if strings.HasPrefix(query, "SELECT data FROM artwork_overrides") {
			count++
		}
	}
	return count
}

// State/query tests only. HTTP response writers, real image decoding and remote
// body transport are covered separately when the artwork runtime is connected.
func TestArtworkStoragePostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable musiccore_go_probe_ database")
	}
	if !transcodeSupported {
		t.Skip("synthetic original identity fixture requires Linux")
	}
	trace := &artworkStorageTracer{}
	cfg.ConnConfig.Tracer = trace
	cfg.MaxConns, cfg.MinConns = 1, 0
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime = time.Hour, time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("synthetic artwork pool failed: %T", err)
	}
	defer pool.Close()
	exec := func(t *testing.T, sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("synthetic artwork SQL failed: %T", err)
		}
	}
	exec(t, artworkStorageFixtureSQL)
	const local = "00000000-0000-4000-8000-000000004101"
	const remote = "00000000-0000-4000-8000-000000004102"
	const private = "00000000-0000-4000-8000-000000004103"
	const orphan = "00000000-0000-4000-8000-000000004104"
	const duplicate = "00000000-0000-4000-8000-000000004105"
	const localLibrary = "00000000-0000-4000-8000-000000004201"
	const remoteLibrary = "00000000-0000-4000-8000-000000004202"
	const privateLibrary = "00000000-0000-4000-8000-000000004203"
	const release = "00000000-0000-4000-8000-000000004301"
	const remoteRelease = "00000000-0000-4000-8000-000000004302"
	const privateRelease = "00000000-0000-4000-8000-000000004303"
	const ownerToken = "synthetic-artwork-owner-token"
	const otherToken = "synthetic-artwork-other-token"
	const adminToken = "synthetic-artwork-admin-token"
	const password = "synthetic-artwork-password"
	const remoteRevision = "synthetic-artwork-source-revision"
	const external = "synthetic song:/한글 %_"
	const cover = "synthetic cover:/한글 %_"
	ownerDigest := sha256.Sum256([]byte(ownerToken))
	otherDigest := sha256.Sum256([]byte(otherToken))
	grants, _ := json.Marshal([]string{localLibrary, remoteLibrary})
	exec(t, `INSERT INTO api_tokens VALUES($1,'owner',$3,false),($2,'other-owner',$3,false)`, hex.EncodeToString(ownerDigest[:]), hex.EncodeToString(otherDigest[:]), json.RawMessage(grants))
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal("synthetic artwork original root failed")
	}
	path := filepath.Join(root, "synthetic.flac")
	if os.WriteFile(path, []byte("WXYZ"), 0600) != nil {
		t.Fatal("synthetic artwork original setup failed")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal("synthetic artwork original stat failed")
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal("synthetic artwork root stat failed")
	}
	stat := reflect.Indirect(reflect.ValueOf(rootInfo.Sys()))
	dev, ino := stat.FieldByName("Dev"), stat.FieldByName("Ino")
	if !dev.IsValid() || !ino.IsValid() {
		t.Fatal("native synthetic artwork root identity unavailable")
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil && !os.IsNotExist(err) {
		t.Fatal("synthetic artwork mount identity read failed")
	}
	identity, err := originalRootIdentity(root, string(mounts), dev.Uint(), ino.Uint())
	if err != nil {
		t.Fatal("synthetic artwork root identity failed")
	}
	audioSHA := sha256.Sum256([]byte("WXYZ"))
	localSHA := hex.EncodeToString(audioSHA[:])
	remoteSHA := strings.Repeat("a", 64)
	customBytes, otherBytes := []byte("synthetic owner cover"), []byte("synthetic other cover")
	customHash := sha256.Sum256(customBytes)
	otherHash := sha256.Sum256(otherBytes)
	customDigest := hex.EncodeToString(customHash[:])
	exec(t, `INSERT INTO libraries VALUES($1,$4,$5,'ready'),($2,'navidrome:synthetic','synthetic','ready'),($3,$4,$5,'ready')`, localLibrary, remoteLibrary, privateLibrary, root, identity)
	exec(t, `INSERT INTO release_tracks VALUES('synthetic-track',$1,'synthetic-recording'),('synthetic-remote-track',$2,'synthetic-remote-recording'),('synthetic-private-track',$3,'synthetic-private-recording')`, release, remoteRelease, privateRelease)
	exec(t, `INSERT INTO file_assets VALUES($1,$6,'synthetic.flac','4',$9,$10,'available','{"has_embedded_art":true,"codec":"FLAC"}','synthetic-track'),
 ($2,$7,'synthetic-external','4','0','','available','{"has_embedded_art":true,"codec":"FLAC"}','synthetic-remote-track'),
 ($3,$8,'synthetic.flac','4',$9,$10,'available','{"has_embedded_art":false,"codec":"FLAC"}','synthetic-private-track'),
 ($4,$6,'synthetic.flac','4',$9,$10,'available','{}','missing-synthetic-track'),
 ($5,$6,'synthetic.flac','4',$9,$10,'available','{"has_embedded_art":"true"}','synthetic-track')`, local, remote, private, orphan, duplicate, localLibrary, remoteLibrary, privateLibrary, strconv.FormatInt(info.ModTime().UnixNano(), 10), localSHA)
	exec(t, `INSERT INTO artwork_states VALUES('owner',$1,true,7),('other-owner',$1,false,9)`, release)
	exec(t, `INSERT INTO artwork_overrides VALUES('owner',$1,$2,$3),('other-owner',$1,$4,$5)`, release, customBytes, customDigest, otherBytes, hex.EncodeToString(otherHash[:]))
	exec(t, `INSERT INTO remote_assets VALUES($1,$2,$3,$4,$5)`, remote, remoteLibrary, external, remoteRevision, cover)
	exec(t, `INSERT INTO remote_originals VALUES($1,$2,7,$3,4,0)`, remote, remoteRevision, remoteSHA)
	var networkCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		networkCalls.Add(1)
		http.Error(w, "artwork state must not contact provider", 500)
	}))
	defer provider.Close()
	backend, _ := url.Parse("http://127.0.0.1:1")
	s := newServer(pool, adminToken, backend)
	s.remote = newRemoteSourcesRuntime()
	defer s.remote.close()
	key := fernet.Key(sha256.Sum256(append([]byte("music-core:source-credentials:v1\x00"), s.mediaSecret...)))
	plain, _ := json.Marshal([]string{remoteLibrary, password})
	credential, err := fernet.EncryptAndSign(plain, &key)
	if err != nil {
		t.Fatal("synthetic artwork credential seal failed")
	}
	exec(t, `INSERT INTO remote_sources VALUES($1,'navidrome',$2,'synthetic-user',$3,true,7)`, remoteLibrary, provider.URL, string(credential))

	assertReleased := func(t *testing.T) {
		t.Helper()
		acquireCtx, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		conn, err := pool.Acquire(acquireCtx)
		if err != nil {
			t.Fatal("artwork state/custom helper retained the sole connection")
		}
		conn.Release()
	}
	statusOf := func(err error) int {
		var core *coreHTTPError
		var media *mediaFailure
		switch {
		case errors.Is(err, errUnauthorized):
			return 401
		case errors.As(err, &core):
			return core.Status
		case errors.As(err, &media):
			return media.status
		}
		return 0
	}
	assertError := func(t *testing.T, err error, status int) {
		t.Helper()
		if err == nil || statusOf(err) != status {
			t.Fatalf("artwork storage error status=%d expected=%d type=%T", statusOf(err), status, err)
		}
		for _, secret := range []string{ownerToken, otherToken, password, string(credential), provider.URL, root} {
			if strings.Contains(err.Error(), secret) {
				t.Fatal("artwork error disclosed credentials or private locations")
			}
		}
		assertReleased(t)
	}
	read := func(t *testing.T, token, id string, offline bool) artworkState {
		t.Helper()
		before := trace.customReads()
		state, err := s.readArtworkState(ctx, "Bearer "+token, id, offline)
		if err != nil {
			t.Fatalf("synthetic artwork state read failed: %T", err)
		}
		if trace.customReads() != before {
			t.Fatal("artwork state eagerly fetched custom bytea")
		}
		assertReleased(t)
		return state
	}
	resetRemote := func(t *testing.T) {
		t.Helper()
		exec(t, `UPDATE remote_sources SET kind='navidrome',url=$1,username='synthetic-user',credential=$2,enabled=true,generation=7`, provider.URL, string(credential))
		exec(t, `UPDATE remote_assets SET external_id=$1,revision=$2,cover_id=$3`, external, remoteRevision, cover)
		exec(t, `UPDATE libraries SET status='ready',root='navidrome:synthetic',root_identity='synthetic' WHERE id=$1`, remoteLibrary)
		exec(t, `UPDATE file_assets SET status='available' WHERE id=$1`, remote)
		exec(t, `DELETE FROM artwork_states WHERE release_id=$1`, remoteRelease)
		exec(t, `DELETE FROM artwork_overrides WHERE release_id=$1`, remoteRelease)
	}

	t.Run("user_scoped_hidden_custom_and_embedded_metadata", func(t *testing.T) {
		state := read(t, ownerToken, local, false)
		if state.actor.User != "owner" || !state.hidden || !state.custom || !state.embedded || state.customDigest != customDigest || state.customSize != int64(len(customBytes)) || state.release != release || state.media != nil {
			t.Fatal("owner artwork metadata projection changed")
		}
		other := read(t, otherToken, local, false)
		if other.hidden || !other.custom || other.customDigest == state.customDigest || artworkSameSource(state, other) {
			t.Fatal("artwork state leaked another user's hidden/override state")
		}
		dupe := read(t, ownerToken, duplicate, false)
		if !dupe.hidden || !dupe.custom || dupe.embedded || dupe.release != release {
			t.Fatal("shared release state or strict boolean embedded hint changed")
		}
	})
	t.Run("custom_data_only_explicit_fetch_and_owner_scoped", func(t *testing.T) {
		for _, test := range []struct {
			token    string
			expected []byte
		}{{ownerToken, customBytes}, {otherToken, otherBytes}} {
			state := read(t, test.token, local, false)
			before := trace.customReads()
			data, err := s.artworkCustom(ctx, state)
			if err != nil || !reflect.DeepEqual(data, test.expected) || trace.customReads() != before+1 {
				t.Fatal("custom byte fetch lost owner/digest/length constraints")
			}
			assertReleased(t)
		}
	})
	t.Run("normal_local_hidden_override_bypass_unavailable_mount", func(t *testing.T) {
		exec(t, `UPDATE libraries SET root='synthetic-does-not-exist',root_identity='changed',status='unavailable' WHERE id=$1`, localLibrary)
		exec(t, `UPDATE file_assets SET status='missing' WHERE id=$1`, local)
		defer func() {
			exec(t, `UPDATE libraries SET root=$2,root_identity=$3,status='ready' WHERE id=$1`, localLibrary, root, identity)
			exec(t, `UPDATE file_assets SET status='available' WHERE id=$1`, local)
		}()
		state := read(t, ownerToken, local, false)
		if !state.hidden || !state.custom || state.asset.Status != "missing" {
			t.Fatal("normal user cover state attempted unavailable original access")
		}
		state = read(t, otherToken, local, false)
		if state.hidden || !state.custom {
			t.Fatal("normal override required mounted original")
		}
	})
	t.Run("offline_clears_user_cover_metadata", func(t *testing.T) {
		state := read(t, ownerToken, local, true)
		if state.hidden || state.custom || state.customDigest != "" || state.customSize != 0 {
			t.Fatal("offline artwork retained user hidden/custom metadata")
		}
		if state.asset.Revision != localSHA || state.release != release {
			t.Fatal("offline local source identity changed")
		}
	})
	t.Run("normal_remote_state_and_old_verified_offline_metadata", func(t *testing.T) {
		normal := read(t, ownerToken, remote, false)
		if normal.media == nil || normal.generation != 7 || normal.cover != cover || normal.media.externalID != external || normal.verified != nil {
			t.Fatal("normal remote artwork metadata contract changed")
		}
		offline := read(t, ownerToken, remote, true)
		if offline.verified == nil || !offlineValid(offline.verified, remoteRevision, 7, float64(time.Now().Unix()), false) || offline.verified.Digest != remoteSHA || offline.verified.Verified != 0 {
			t.Fatal("offline artwork failed to preserve old verified original metadata")
		}
	})
	t.Run("normal_remote_hidden_or_custom_bypass_disabled_source", func(t *testing.T) {
		defer resetRemote(t)
		exec(t, `UPDATE remote_sources SET enabled=false,credential='synthetic-broken'`)
		exec(t, `INSERT INTO artwork_states VALUES('owner',$1,true,1)`, remoteRelease)
		state := read(t, ownerToken, remote, false)
		if !state.hidden || state.media != nil {
			t.Fatal("hidden remote artwork required disabled source")
		}
		_, err := s.readArtworkState(ctx, "Bearer "+ownerToken, remote, true)
		assertError(t, err, 409)
		exec(t, `UPDATE artwork_states SET hidden=false WHERE release_id=$1`, remoteRelease)
		exec(t, `INSERT INTO artwork_overrides VALUES('owner',$1,$2,$3)`, remoteRelease, customBytes, customDigest)
		state = read(t, ownerToken, remote, false)
		if !state.custom || state.media != nil {
			t.Fatal("remote custom artwork required disabled source")
		}
		_, err = s.readArtworkState(ctx, "Bearer "+ownerToken, remote, true)
		assertError(t, err, 409)
	})
	t.Run("remote_registry_errors_sanitized", func(t *testing.T) {
		for _, test := range []struct {
			sql    string
			status int
		}{
			{`UPDATE remote_sources SET enabled=false`, 409}, {`UPDATE remote_sources SET credential='synthetic-broken'`, 409},
			{`UPDATE remote_sources SET kind='unsupported-synthetic'`, 503}, {`UPDATE remote_sources SET url='file:///synthetic-private'`, 409},
			{`UPDATE libraries SET status='unavailable' WHERE id='` + remoteLibrary + `'`, 409},
			{`UPDATE file_assets SET status='missing' WHERE id='` + remote + `'`, 409},
		} {
			resetRemote(t)
			exec(t, test.sql)
			for _, offline := range []bool{false, true} {
				_, err := s.readArtworkState(ctx, "Bearer "+ownerToken, remote, offline)
				assertError(t, err, test.status)
			}
		}
		resetRemote(t)
	})
	t.Run("current_permissions_owner_named_token_is_not_admin", func(t *testing.T) {
		for _, offline := range []bool{false, true} {
			_, err := s.readArtworkState(ctx, "Bearer "+ownerToken, private, offline)
			assertError(t, err, 404)
			state := read(t, adminToken, private, offline)
			if state.actor.User != "owner" || state.asset.Library != privateLibrary {
				t.Fatal("administrator complete library scope changed")
			}
		}
		exec(t, `UPDATE api_tokens SET library_ids='[]' WHERE digest=$1`, hex.EncodeToString(ownerDigest[:]))
		defer exec(t, `UPDATE api_tokens SET library_ids=$2 WHERE digest=$1`, hex.EncodeToString(ownerDigest[:]), json.RawMessage(grants))
		_, err := s.readArtworkState(ctx, "Bearer "+ownerToken, local, false)
		assertError(t, err, 404)
	})
	t.Run("revoked_missing_and_cancelled_authorization", func(t *testing.T) {
		exec(t, `UPDATE api_tokens SET revoked=true WHERE digest=$1`, hex.EncodeToString(ownerDigest[:]))
		_, err := s.readArtworkState(ctx, "Bearer "+ownerToken, local, false)
		assertError(t, err, 401)
		exec(t, `UPDATE api_tokens SET revoked=false WHERE digest=$1`, hex.EncodeToString(ownerDigest[:]))
		_, err = s.readArtworkState(ctx, "", local, false)
		assertError(t, err, 401)
		cancelled, stop := context.WithCancel(ctx)
		stop()
		_, err = s.readArtworkState(cancelled, "Bearer "+ownerToken, local, false)
		if !errors.Is(err, context.Canceled) {
			t.Fatal("cancelled state query was not cancelled")
		}
		assertReleased(t)
	})
	t.Run("missing_asset_release_join_and_registry_rows", func(t *testing.T) {
		for _, id := range []string{"missing-synthetic", orphan} {
			for _, offline := range []bool{false, true} {
				_, err := s.readArtworkState(ctx, "Bearer "+ownerToken, id, offline)
				assertError(t, err, 404)
			}
		}
		exec(t, `DELETE FROM remote_sources`)
		_, err := s.readArtworkState(ctx, "Bearer "+ownerToken, remote, false)
		assertError(t, err, 409)
		exec(t, `INSERT INTO remote_sources VALUES($1,'navidrome',$2,'synthetic-user',$3,true,7)`, remoteLibrary, provider.URL, string(credential))
	})
	t.Run("missing_verified_state_is_not_fabricated", func(t *testing.T) {
		exec(t, `DELETE FROM remote_originals`)
		state := read(t, ownerToken, remote, true)
		if state.verified != nil {
			t.Fatal("pending remote artwork fabricated a verified original")
		}
		// The HTTP layer owns expected-revision/validity checks; state loading
		// deliberately represents pending as nil instead of inventing a checksum.
		exec(t, `INSERT INTO remote_originals VALUES($1,$2,7,$3,4,0)`, remote, remoteRevision, remoteSHA)
	})
	t.Run("stale_custom_digest_and_length_are_conflicts", func(t *testing.T) {
		old := read(t, ownerToken, local, false)
		exec(t, `UPDATE artwork_overrides SET digest=repeat('b',64) WHERE user_id='owner'`)
		_, err := s.artworkCustom(ctx, old)
		assertError(t, err, 409)
		exec(t, `UPDATE artwork_overrides SET digest=$1,data=data||decode('00','hex') WHERE user_id='owner'`, customDigest)
		_, err = s.artworkCustom(ctx, old)
		assertError(t, err, 409)
		exec(t, `UPDATE artwork_overrides SET data=$1,digest=$2 WHERE user_id='owner'`, customBytes, customDigest)
	})
	t.Run("oversized_custom_rejected_before_byte_query", func(t *testing.T) {
		exec(t, `UPDATE artwork_overrides SET data=decode(repeat('00',(32*1024*1024)+1),'hex') WHERE user_id='owner'`)
		defer exec(t, `UPDATE artwork_overrides SET data=$1 WHERE user_id='owner'`, customBytes)
		state := read(t, ownerToken, local, false)
		if state.customSize != (32<<20)+1 {
			t.Fatal("oversized custom metadata length changed")
		}
		before := trace.customReads()
		_, err := s.artworkCustom(ctx, state)
		assertError(t, err, 413)
		if trace.customReads() != before {
			t.Fatal("oversized custom bytes were loaded before admission")
		}
	})
	t.Run("local_source_mutation_fences", func(t *testing.T) {
		before := read(t, ownerToken, local, true)
		if before.asset.Status != "available" || before.asset.LibraryStatus != "ready" {
			t.Fatal("local mutation fixture was contaminated by an earlier subtest")
		}
		for _, test := range []struct{ sql, undo string }{
			{`UPDATE libraries SET root='changed' WHERE root NOT LIKE 'navidrome:%'`, `UPDATE libraries SET root=$1 WHERE root NOT LIKE 'navidrome:%'`},
			{`UPDATE libraries SET status='unavailable' WHERE root NOT LIKE 'navidrome:%'`, `UPDATE libraries SET status='ready'`},
			{`UPDATE file_assets SET status='missing'`, `UPDATE file_assets SET status='available'`},
		} {
			exec(t, test.sql)
			after := read(t, ownerToken, local, true)
			if artworkSameSource(before, after) {
				t.Fatal("local source mutation did not fence prior artwork state")
			}
			if strings.Contains(test.undo, "$1") {
				exec(t, test.undo, root)
			} else {
				exec(t, test.undo)
			}
		}
	})
	t.Run("remote_source_mutation_fences", func(t *testing.T) {
		before := read(t, ownerToken, remote, false)
		for _, mutation := range []string{`UPDATE remote_sources SET generation=8`, `UPDATE remote_sources SET username='changed'`, `UPDATE remote_assets SET cover_id='changed'`, `UPDATE remote_assets SET revision='changed'`} {
			exec(t, mutation)
			after := read(t, ownerToken, remote, false)
			if artworkSameSource(before, after) {
				t.Fatal("remote source mutation did not fence prior artwork state")
			}
			resetRemote(t)
		}
	})
	t.Run("hidden_override_and_release_mutation_fences", func(t *testing.T) {
		before := read(t, ownerToken, local, false)
		exec(t, `UPDATE artwork_states SET hidden=false WHERE user_id='owner'`)
		after := read(t, ownerToken, local, false)
		if artworkSameSource(before, after) {
			t.Fatal("hidden setting change did not fence response")
		}
		exec(t, `UPDATE artwork_states SET hidden=true WHERE user_id='owner'`)
		exec(t, `UPDATE artwork_overrides SET digest=repeat('b',64) WHERE user_id='owner'`)
		after = read(t, ownerToken, local, false)
		if artworkSameSource(before, after) {
			t.Fatal("override digest change did not fence response")
		}
		exec(t, `UPDATE artwork_overrides SET digest=$1 WHERE user_id='owner'`, customDigest)
		exec(t, `UPDATE release_tracks SET release_id=$1 WHERE id='synthetic-track'`, privateRelease)
		after = read(t, ownerToken, local, false)
		if artworkSameSource(before, after) || after.hidden || after.custom {
			t.Fatal("release change retained another release's cover state")
		}
		exec(t, `UPDATE release_tracks SET release_id=$1 WHERE id='synthetic-track'`, release)
	})
	t.Run("missing_track_art_uses_only_the_same_release", func(t *testing.T) {
		exec(t, `ALTER TABLE file_assets ADD COLUMN catalog_duplicate boolean NOT NULL DEFAULT false`)
		exec(t, `DELETE FROM artwork_states`)
		exec(t, `DELETE FROM artwork_overrides`)
		var cover bytes.Buffer
		if err := png.Encode(&cover, image.NewGray(image.Rect(0, 0, 3000, 3000))); err != nil {
			t.Fatal(err)
		}
		frame := lyricsEmbeddedTestFrame("APIC", append([]byte("\x03image/png\x00\x03synthetic\x00"), cover.Bytes()...))
		audio := lyricsEmbeddedTestID3(frame)
		mpeg := append([]byte{255, 251, 144, 100}, make([]byte, 413)...)
		audio = append(audio, bytes.Repeat(mpeg, 16)...)
		artworkLocalWrite(t, filepath.Join(root, "embedded.mp3"), audio)
		exec(t, `UPDATE file_assets SET relative_path='embedded.mp3', tags='{"has_embedded_art":true}' WHERE id=$1`, duplicate)
		exec(t, `UPDATE file_assets SET tags='{"has_embedded_art":false}' WHERE id=$1`, local)
		s.artwork = newArtworkRuntime("", 0, artworkResize)
		defer s.artwork.close()
		request := func(query string) *httptest.ResponseRecorder {
			r := httptest.NewRequest("GET", "/api/assets/"+local+"/artwork"+query, nil)
			r.Header.Set("Authorization", "Bearer "+adminToken)
			w := httptest.NewRecorder()
			if !s.serveArtwork(w, r) {
				t.Fatal("artwork route fell through")
			}
			return w
		}
		original := request("")
		if original.Code != 200 || !bytes.Equal(original.Body.Bytes(), cover.Bytes()) {
			t.Fatalf("original bytes missing from same-release track (HTTP %d)", original.Code)
		}
		thumbnail := request("?size=384")
		info, err := webp.DecodeConfig(thumbnail.Body)
		if thumbnail.Code != 200 || err != nil || info.Width != 384 || info.Height != 384 {
			t.Fatalf("same-release thumbnail failed (HTTP %d): %v", thumbnail.Code, err)
		}
		exec(t, `UPDATE file_assets SET release_track_id='synthetic-private-track' WHERE id=$1`, duplicate)
		if w := request(""); w.Code != 204 {
			t.Fatalf("other edition's image used after release changed (HTTP %d)", w.Code)
		}
	})
	if networkCalls.Load() != 0 {
		t.Fatal("artwork state/query helper performed provider I/O")
	}
	assertReleased(t)
}
