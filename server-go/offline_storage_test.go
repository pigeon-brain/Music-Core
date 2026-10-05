package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fernet/fernet-go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// All writes address TEMP relations on one connection in a disposable DB.
// No catalog, credentials or original files from the installation are used.
const offlineStorageFixtureSQL = `
CREATE TEMP TABLE libraries(id varchar PRIMARY KEY,root text,root_identity text,status varchar) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE file_assets(id varchar PRIMARY KEY,library_id varchar,relative_path text,size varchar,mtime_ns varchar,content_hash varchar,status varchar,tags jsonb) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE api_tokens(digest varchar PRIMARY KEY,user_id varchar,library_ids json,revoked boolean) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE remote_assets(asset_id varchar PRIMARY KEY,source_id varchar,external_id varchar,revision varchar) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE remote_sources(library_id varchar PRIMARY KEY,kind varchar,url text,username varchar,credential text,enabled boolean,generation integer) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE remote_originals(asset_id varchar PRIMARY KEY,source_revision varchar,source_generation integer,sha256 varchar,size bigint,verified_at double precision) ON COMMIT PRESERVE ROWS;
`

type offlineStorageGate struct {
	entered, resumed, exited chan struct{}
	enter, resume, exit      sync.Once
}

func newOfflineStorageGate() *offlineStorageGate {
	return &offlineStorageGate{entered: make(chan struct{}), resumed: make(chan struct{}), exited: make(chan struct{})}
}

func (g *offlineStorageGate) release() { g.resume.Do(func() { close(g.resumed) }) }

type offlineStorageProviderPlan struct {
	body     string
	mode     string
	mutation string
	gate     *offlineStorageGate
}

type offlineStorageHTTPResult struct {
	status int
	header http.Header
	body   []byte
	err    error
}

// This is a ResponseController/handler shutdown test, not a TCP backpressure
// test. A write stays blocked until the real handler applies its write deadline.
type offlineStorageBlockedWriter struct {
	header                http.Header
	entered, interrupted  chan struct{}
	enter, interrupt      sync.Once
	status, deadlineCalls atomic.Int32
	returned, usedAfter   atomic.Bool
	invalidDeadline       atomic.Bool
}

func (w *offlineStorageBlockedWriter) Header() http.Header    { return w.header }
func (w *offlineStorageBlockedWriter) WriteHeader(status int) { w.status.Store(int32(status)) }
func (w *offlineStorageBlockedWriter) Write([]byte) (int, error) {
	w.enter.Do(func() { close(w.entered) })
	<-w.interrupted
	return 0, os.ErrDeadlineExceeded
}
func (w *offlineStorageBlockedWriter) SetWriteDeadline(deadline time.Time) error {
	if w.returned.Load() {
		w.usedAfter.Store(true)
	}
	if deadline.IsZero() || deadline.After(time.Now()) {
		w.invalidDeadline.Store(true)
	}
	w.deadlineCalls.Add(1)
	w.interrupt.Do(func() { close(w.interrupted) })
	return nil
}

func offlineStorageAwait(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("synthetic offline barrier did not complete")
	}
}

func TestOfflineStoragePostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable musiccore_go_probe_ database")
	}
	if !transcodeSupported {
		t.Skip("native offline descriptor cache requires Linux")
	}
	cfg.MaxConns, cfg.MinConns = 1, 0
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime = time.Hour, time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("disposable offline pool failed: %T", err)
	}
	defer pool.Close()
	exec := func(t *testing.T, sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("synthetic offline SQL failed: %T", err)
		}
	}
	exec(t, offlineStorageFixtureSQL)
	const asset = "00000000-0000-0000-0000-00000000a001"
	const library = "00000000-0000-0000-0000-00000000a002"
	const token = "synthetic-offline-storage-token"
	const password = "synthetic-offline-password"
	const external = "synthetic song:/한글 %_"
	const revision = "synthetic-metadata-revision"
	digest := sha256.Sum256([]byte(token))
	tokenDigest := hex.EncodeToString(digest[:])
	grants, _ := json.Marshal([]string{library})
	exec(t, `INSERT INTO libraries VALUES($1,'navidrome:synthetic','synthetic','ready')`, library)
	exec(t, `INSERT INTO file_assets VALUES($1,$2,'synthetic-external','4','0','','available','{"codec":"FLAC"}')`, asset, library)
	exec(t, `INSERT INTO api_tokens VALUES($1,'owner',$2,false)`, tokenDigest, json.RawMessage(grants))

	var calls atomic.Int32
	var providerPlan atomic.Pointer[offlineStorageProviderPlan]
	providerPlan.Store(&offlineStorageProviderPlan{body: "ABCD"})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		plan := providerPlan.Load()
		if plan.gate != nil {
			defer plan.gate.exit.Do(func() { close(plan.gate.exited) })
		}
		acquire := func() *pgxpool.Conn {
			acquireCtx, stop := context.WithTimeout(r.Context(), time.Second)
			defer stop()
			conn, err := pool.Acquire(acquireCtx)
			if err != nil {
				t.Error("provider I/O retained the sole DB connection")
				return nil
			}
			return conn
		}
		conn := acquire()
		if conn == nil {
			http.Error(w, "synthetic unavailable", 503)
			return
		}
		conn.Release()
		if r.Method != "POST" || r.URL.Path != "/rest/stream.view" || r.ParseForm() != nil || r.Form.Get("id") != external ||
			r.Form.Get("u") != "synthetic-user" || r.Form.Get("format") != "raw" || r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("Range") != "" {
			t.Error("offline download did not request the exact authenticated original")
		}
		wireDigest := md5.Sum([]byte(password + r.Form.Get("s")))
		if len(r.Form.Get("s")) != 24 || r.Form.Get("t") != hex.EncodeToString(wireDigest[:]) {
			t.Error("registered source credential was not used")
		}
		body := plan.body
		w.Header().Set("Content-Type", "audio/flac")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		if plan.mode == "truncated" {
			w.Header().Set("Content-Length", "4")
		}
		if plan.mode == "invalid-mime" {
			w.Header().Set("Content-Type", "application/json")
		}
		if plan.mode == "gzip" {
			w.Header().Set("Content-Encoding", "gzip")
		}
		if plan.gate != nil || plan.mutation != "" {
			// Flush a partial body, edit through the released DB connection, then
			// finish it. The publication gate must see the edited rows, without sleeps.
			if len(body) < 2 {
				t.Error("invalid synthetic offline barrier body")
				return
			}
			_, _ = io.WriteString(w, body[:2])
			w.(http.Flusher).Flush()
			if plan.gate != nil {
				plan.gate.enter.Do(func() { close(plan.gate.entered) })
				select {
				case <-plan.gate.resumed:
				case <-r.Context().Done():
					return
				}
			}
			if plan.mutation != "" {
				conn := acquire()
				if conn == nil {
					return
				}
				_, err := conn.Exec(r.Context(), plan.mutation)
				conn.Release()
				if err != nil {
					t.Errorf("synthetic late provider edit failed: %T", err)
					return
				}
			}
			_, _ = io.WriteString(w, body[2:])
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	defer upstream.Close()
	backend, _ := url.Parse("http://127.0.0.1:1")
	s := newServer(pool, "synthetic-offline-admin", backend)
	s.remote = newRemoteSourcesRuntime()
	cacheDir := filepath.Join(t.TempDir(), "offline")
	s.offline, err = newOfflineCache(cacheDir, 1<<20)
	if err != nil {
		s.remote.close()
		t.Fatalf("synthetic offline cache init failed: %T", err)
	}
	defer func() {
		if err := s.offline.close(); err != nil {
			t.Errorf("offline cache cleanup failed: %T", err)
		}
		s.remote.close()
	}()
	key := fernet.Key(sha256.Sum256(append([]byte("music-core:source-credentials:v1\x00"), s.mediaSecret...)))
	plain, _ := json.Marshal([]string{library, password})
	credential, err := fernet.EncryptAndSign(plain, &key)
	if err != nil {
		t.Fatal("synthetic source credential seal failed")
	}
	exec(t, `INSERT INTO remote_sources VALUES($1,'navidrome',$2,'synthetic-user',$3,true,1)`, library, upstream.URL, string(credential))
	exec(t, `INSERT INTO remote_assets VALUES($1,$2,$3,$4)`, asset, library, external, revision)
	host := httptest.NewServer(s)
	defer host.Close()
	client := host.Client()
	client.Timeout = 8 * time.Second
	prepareURL := "/api/offline/assets/" + asset + "/prepare"
	contentURL := func(hash string) string { return "/api/offline/assets/" + asset + "/content?revision=" + hash }
	sha := func(body string) string { sum := sha256.Sum256([]byte(body)); return hex.EncodeToString(sum[:]) }
	perform := func(requestCtx context.Context, method, path string, headers http.Header) offlineStorageHTTPResult {
		r, err := http.NewRequestWithContext(requestCtx, method, host.URL+path, nil)
		if err != nil {
			return offlineStorageHTTPResult{err: err}
		}
		r.Header.Set("Authorization", "Bearer "+token)
		for name, values := range headers {
			r.Header[name] = append([]string{}, values...)
		}
		response, err := client.Do(r)
		if err != nil {
			return offlineStorageHTTPResult{err: err}
		}
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		return offlineStorageHTTPResult{status: response.StatusCode, header: response.Header.Clone(), body: body, err: err}
	}
	check := func(t *testing.T, result offlineStorageHTTPResult, expected int) offlineStorageHTTPResult {
		t.Helper()
		if result.err != nil || result.status != expected {
			t.Fatalf("offline HTTP status=%d expected=%d error=%T", result.status, expected, result.err)
		}
		for _, private := range []string{password, token, string(credential), upstream.URL, "private-upstream-diagnostic"} {
			if bytes.Contains(result.body, []byte(private)) || strings.Contains(result.header.Get("Location"), private) {
				t.Fatal("offline HTTP disclosed synthetic private provider material")
			}
		}
		return result
	}
	request := func(t *testing.T, method, path string, headers http.Header, expected int) offlineStorageHTTPResult {
		t.Helper()
		return check(t, perform(ctx, method, path, headers), expected)
	}
	metadata := func(t *testing.T) *offlineOriginal {
		t.Helper()
		row := &offlineOriginal{Asset: asset}
		err := pool.QueryRow(ctx, `SELECT source_revision,source_generation,sha256,size,verified_at FROM remote_originals WHERE asset_id=$1`, asset).
			Scan(&row.Revision, &row.Generation, &row.Digest, &row.Size, &row.Verified)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			t.Fatalf("synthetic verification metadata read failed: %T", err)
		}
		return row
	}
	assertIdle := func(t *testing.T) {
		t.Helper()
		s.offline.mu.Lock()
		defer s.offline.mu.Unlock()
		if len(s.offline.locks) != 0 || len(s.offline.stages) != 0 || len(s.offline.leases) != 0 || len(s.offline.parallel) != 0 {
			t.Fatal("offline request leaked a lock, stage, lease or download slot")
		}
	}
	assertNoParts := func(t *testing.T) {
		t.Helper()
		entries, err := os.ReadDir(cacheDir)
		if err != nil {
			t.Fatal("synthetic offline cache listing failed")
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".part") {
				t.Fatal("unfinished original survived request cleanup")
			}
		}
		assertIdle(t)
	}
	reset := func(t *testing.T) {
		t.Helper()
		assertIdle(t)
		exec(t, `DELETE FROM remote_originals; UPDATE libraries SET status='ready'; UPDATE file_assets SET status='available',size='4';`)
		exec(t, `UPDATE api_tokens SET revoked=false,library_ids=$1`, json.RawMessage(grants))
		exec(t, `UPDATE remote_sources SET enabled=true,generation=1,credential=$1`, string(credential))
		exec(t, `UPDATE remote_assets SET external_id=$1,revision=$2`, external, revision)
		entries, err := os.ReadDir(cacheDir)
		if err != nil {
			t.Fatal("synthetic offline cache reset failed")
		}
		for _, entry := range entries {
			if !offlineDigest.MatchString(strings.TrimSuffix(entry.Name(), ".audio")) || !strings.HasSuffix(entry.Name(), ".audio") {
				t.Fatal("unexpected file in isolated offline test cache")
			}
			if err := os.Remove(filepath.Join(cacheDir, entry.Name())); err != nil {
				t.Fatal("synthetic disposable original removal failed")
			}
		}
		providerPlan.Store(&offlineStorageProviderPlan{body: "ABCD"})
		calls.Store(0)
	}
	prepare := func(t *testing.T, expectedBody string) *offlineOriginal {
		t.Helper()
		result := request(t, "POST", prepareURL, nil, 200)
		var value map[string]any
		if tracksDecode(result.body, &value) != nil || len(value) != 3 || value["id"] != asset || value["sha256"] != sha(expectedBody) || !playbackIntegerEqual(value["bytes"], len(expectedBody)) || result.header.Get("Cache-Control") != "private, no-store" {
			t.Fatal("offline prepare JSON did not describe the actual original bytes")
		}
		row := metadata(t)
		if row == nil || row.Digest != sha(expectedBody) || row.Size != int64(len(expectedBody)) || row.Revision != revision || row.Generation != 1 || row.Verified <= float64(time.Now().Unix()-60) {
			t.Fatal("prepared SHA, bytes or source identity was not stored")
		}
		assertNoParts(t)
		return row
	}
	t.Run("prepare_content_head_range_and_eviction", func(t *testing.T) {
		reset(t)
		row := prepare(t, "ABCD")
		for _, test := range []struct {
			method, rangeValue, body, contentRange string
			status, length                         int
		}{
			{"GET", "", "ABCD", "", 200, 4},
			{"HEAD", "", "", "", 200, 4},
			{"GET", "bytes=1-2", "BC", "bytes 1-2/4", 206, 2},
			{"HEAD", "bytes=1-2", "", "bytes 1-2/4", 206, 2},
		} {
			headers := http.Header{}
			if test.rangeValue != "" {
				headers.Set("Range", test.rangeValue)
			}
			result := request(t, test.method, contentURL(row.Digest), headers, test.status)
			if string(result.body) != test.body || result.header.Get("Content-Length") != strconv.Itoa(test.length) || result.header.Get("Content-Range") != test.contentRange ||
				result.header.Get("ETag") != `"`+row.Digest+`"` || result.header.Get("X-Content-SHA256") != row.Digest || result.header.Get("Accept-Ranges") != "bytes" ||
				result.header.Get("Cache-Control") != "private, no-store" || result.header.Get("Referrer-Policy") != "no-referrer" || result.header.Get("X-Content-Type-Options") != "nosniff" {
				t.Fatal("verified original body or HTTP headers changed")
			}
		}
		prepare(t, "ABCD")
		if calls.Load() != 1 {
			t.Fatal("valid prepared cache hit downloaded again")
		}
		if err := os.Remove(filepath.Join(cacheDir, row.Digest+".audio")); err != nil {
			t.Fatal("synthetic eviction failed")
		}
		retained := metadata(t)
		if retained == nil || *retained != *row {
			t.Fatal("byte eviction discarded verification metadata")
		}
		result := request(t, "GET", contentURL(row.Digest), nil, 200)
		if string(result.body) != "ABCD" || calls.Load() != 2 || metadata(t).Digest != row.Digest {
			t.Fatal("evicted original did not re-fetch the same verified bytes")
		}
		assertNoParts(t)
	})
	t.Run("same_metadata_new_bytes_replaces_digest_before_changed_response", func(t *testing.T) {
		reset(t)
		old := prepare(t, "ABCD")
		exec(t, `UPDATE remote_originals SET verified_at=0`)
		providerPlan.Store(&offlineStorageProviderPlan{body: "ABCE"})
		result := request(t, "GET", contentURL(old.Digest), nil, 503)
		if result.header.Get("Retry-After") != "2" || calls.Load() != 2 {
			t.Fatal("changed original did not request a manifest refresh")
		}
		updated := metadata(t)
		if updated == nil || updated.Digest != sha("ABCE") || updated.Size != 4 || updated.Revision != old.Revision || updated.Generation != old.Generation {
			t.Fatal("changed bytes were not verified under the unchanged metadata revision")
		}
		prepare(t, "ABCE")
		request(t, "GET", contentURL(old.Digest), nil, 503)
		newContent := request(t, "GET", contentURL(updated.Digest), nil, 200)
		if string(newContent.body) != "ABCE" || calls.Load() != 2 {
			t.Fatal("new verified original was not usable without another download")
		}
		assertNoParts(t)
	})
	t.Run("expired_verification_redownloads_same_original", func(t *testing.T) {
		reset(t)
		old := prepare(t, "ABCD")
		exec(t, `UPDATE remote_originals SET verified_at=$1`, float64(time.Now().Unix()-31*24*3600))
		fresh := prepare(t, "ABCD")
		if calls.Load() != 2 || fresh.Digest != old.Digest || fresh.Verified < old.Verified {
			t.Fatal("old verification age did not cause a fresh byte check")
		}
	})
	for _, test := range []struct {
		name, body, mode string
		status           int
	}{
		{"truncated_body", "AB", "truncated", 502},
		{"size_mismatch_before_body", "ABC", "", 409},
		{"invalid_mime", "private-upstream-diagnostic", "invalid-mime", 502},
		{"unexpected_encoding", "ABCD", "gzip", 502},
		{"empty_original", "", "", 502},
	} {
		t.Run(test.name, func(t *testing.T) {
			reset(t)
			if test.body == "" {
				exec(t, `UPDATE file_assets SET size='0'`)
			}
			providerPlan.Store(&offlineStorageProviderPlan{body: test.body, mode: test.mode})
			request(t, "POST", prepareURL, nil, test.status)
			if calls.Load() != 1 || metadata(t) != nil {
				t.Fatal("failed download published verification metadata")
			}
			assertNoParts(t)
		})
	}
	// These late checks deliberately strengthen Python's prepare boundary:
	// current token grants, library status and external ID are checked after I/O.
	for _, test := range []struct {
		name, mutation string
		status         int
	}{
		{"source_generation", `UPDATE remote_sources SET generation=2`, 409},
		{"catalog_revision", `UPDATE remote_assets SET revision='changed'`, 409},
		{"source_disabled", `UPDATE remote_sources SET enabled=false`, 409},
		{"library_unavailable", `UPDATE libraries SET status='unavailable'`, 409},
		{"asset_unavailable", `UPDATE file_assets SET status='missing'`, 409},
		{"token_revoked", `UPDATE api_tokens SET revoked=true`, 401},
		{"grants_removed", `UPDATE api_tokens SET library_ids='[]'::json`, 404},
		{"external_id_changed", `UPDATE remote_assets SET external_id='another synthetic ID'`, 409},
	} {
		t.Run("late_"+test.name, func(t *testing.T) {
			reset(t)
			gate := newOfflineStorageGate()
			defer gate.release()
			providerPlan.Store(&offlineStorageProviderPlan{body: "ABCD", mutation: test.mutation, gate: gate})
			done := make(chan offlineStorageHTTPResult, 1)
			go func() { done <- perform(ctx, "POST", prepareURL, nil) }()
			offlineStorageAwait(t, gate.entered)
			gate.release()
			select {
			case result := <-done:
				check(t, result, test.status)
			case <-time.After(8 * time.Second):
				t.Fatal("late-gated original request did not finish")
			}
			if calls.Load() != 1 || metadata(t) != nil {
				t.Fatal("late source or authorization edit published stale metadata")
			}
			assertNoParts(t)
		})
	}
	t.Run("same_asset_concurrent_prepare_shares_one_download", func(t *testing.T) {
		reset(t)
		gate := newOfflineStorageGate()
		defer gate.release()
		providerPlan.Store(&offlineStorageProviderPlan{body: "ABCD", gate: gate})
		done := make(chan offlineStorageHTTPResult, 2)
		go func() { done <- perform(ctx, "POST", prepareURL, nil) }()
		offlineStorageAwait(t, gate.entered)
		go func() { done <- perform(ctx, "POST", prepareURL, nil) }()
		// Observe that both real requests entered the asset lock before releasing
		// the provider. Yield to their goroutines; no time-based synchronization.
		waitCtx, stop := context.WithTimeout(ctx, 4*time.Second)
		defer stop()
		for {
			s.offline.mu.Lock()
			lock := s.offline.locks[asset]
			contended := lock != nil && lock.users == 2
			s.offline.mu.Unlock()
			if contended {
				break
			}
			if waitCtx.Err() != nil {
				t.Fatal("second HTTP prepare did not contend on the same asset")
			}
			runtime.Gosched()
		}
		gate.release()
		var first []byte
		for range 2 {
			select {
			case result := <-done:
				check(t, result, 200)
				if first == nil {
					first = result.body
				} else if !bytes.Equal(first, result.body) {
					t.Fatal("concurrent prepares returned different verification identities")
				}
			case <-time.After(8 * time.Second):
				t.Fatal("concurrent offline prepare did not finish")
			}
		}
		if calls.Load() != 1 || metadata(t) == nil || metadata(t).Digest != sha("ABCD") {
			t.Fatal("same asset preparation duplicated its provider download")
		}
		assertNoParts(t)
	})
	t.Run("cancel_during_receive_discards_stage", func(t *testing.T) {
		reset(t)
		gate := newOfflineStorageGate()
		defer gate.release()
		providerPlan.Store(&offlineStorageProviderPlan{body: "ABCD", gate: gate})
		requestCtx, stop := context.WithCancel(ctx)
		defer stop()
		done := make(chan error, 1)
		go func() {
			_, _, release, err := s.prepareRemoteOffline(requestCtx, "Bearer "+token, asset, "")
			if release != nil {
				release()
			}
			done <- err
		}()
		offlineStorageAwait(t, gate.entered)
		stop()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled preparation error=%T", err)
			}
		case <-time.After(8 * time.Second):
			t.Fatal("canceled preparation retained its input or cache lock")
		}
		offlineStorageAwait(t, gate.exited)
		if metadata(t) != nil {
			t.Fatal("canceled download published metadata")
		}
		assertNoParts(t)
	})
	t.Run("hostile_digest_path_does_not_publish_or_follow_link", func(t *testing.T) {
		reset(t)
		outside := filepath.Join(t.TempDir(), "synthetic-do-not-change")
		if os.WriteFile(outside, []byte("KEEP"), 0600) != nil || os.Symlink(outside, filepath.Join(cacheDir, sha("ABCD")+".audio")) != nil {
			t.Fatal("synthetic cache link setup failed")
		}
		request(t, "POST", prepareURL, nil, 502)
		data, err := os.ReadFile(outside)
		if err != nil || string(data) != "KEEP" || metadata(t) != nil {
			t.Fatal("hostile cache entry changed a file or published metadata")
		}
		assertNoParts(t)
	})
	t.Run("local_checked_original_content_and_revision", func(t *testing.T) {
		const localAsset = "00000000-0000-0000-0000-00000000a003"
		const localLibrary = "00000000-0000-0000-0000-00000000a004"
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal("synthetic local original root failed")
		}
		name := filepath.Join(root, "synthetic.flac")
		if err := os.WriteFile(name, []byte("WXYZ"), 0600); err != nil {
			t.Fatal("synthetic local original setup failed")
		}
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal("synthetic local original stat failed")
		}
		rootInfo, err := os.Stat(root)
		if err != nil {
			t.Fatal("synthetic local root stat failed")
		}
		// Reuse the actual identity helper. Reflection permits this all-platform
		// test file to compile on Windows; this test already requires Linux above.
		stat := reflect.Indirect(reflect.ValueOf(rootInfo.Sys()))
		dev, ino := stat.FieldByName("Dev"), stat.FieldByName("Ino")
		if !dev.IsValid() || !ino.IsValid() {
			t.Fatal("native local root identity fields unavailable")
		}
		mounts, err := os.ReadFile("/proc/self/mountinfo")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal("synthetic local mount identity read failed")
		}
		identity, err := originalRootIdentity(root, string(mounts), dev.Uint(), ino.Uint())
		if err != nil {
			t.Fatal("synthetic local root identity failed")
		}
		localDigest := sha("WXYZ")
		exec(t, `INSERT INTO libraries VALUES($1,$2,$3,'ready')`, localLibrary, root, identity)
		exec(t, `INSERT INTO file_assets VALUES($1,$2,'synthetic.flac',$3,$4,$5,'available','{"codec":"FLAC"}')`,
			localAsset, localLibrary, strconv.FormatInt(info.Size(), 10), strconv.FormatInt(info.ModTime().UnixNano(), 10), localDigest)
		defer func() {
			exec(t, `UPDATE api_tokens SET library_ids=$1`, json.RawMessage(grants))
			exec(t, `DELETE FROM file_assets WHERE id=$1`, localAsset)
			exec(t, `DELETE FROM libraries WHERE id=$1`, localLibrary)
		}()
		localGrants, _ := json.Marshal([]string{library, localLibrary})
		exec(t, `UPDATE api_tokens SET library_ids=$1`, json.RawMessage(localGrants))
		url := "/api/offline/assets/" + localAsset + "/content?revision=" + localDigest
		before := calls.Load()
		request(t, "POST", "/api/offline/assets/"+localAsset+"/prepare", nil, 400)
		for _, test := range []struct {
			method, rangeValue, body, contentRange string
			status, length                         int
		}{
			{"GET", "", "WXYZ", "", 200, 4},
			{"HEAD", "", "", "", 200, 4},
			{"GET", "bytes=1-2", "XY", "bytes 1-2/4", 206, 2},
		} {
			headers := http.Header{}
			if test.rangeValue != "" {
				headers.Set("Range", test.rangeValue)
			}
			result := request(t, test.method, url, headers, test.status)
			if string(result.body) != test.body || result.header.Get("Content-Length") != strconv.Itoa(test.length) || result.header.Get("Content-Range") != test.contentRange ||
				result.header.Get("ETag") != `"`+localDigest+`"` || result.header.Get("X-Content-SHA256") != localDigest || result.header.Get("Content-Type") != "audio/flac" || result.header.Get("Accept-Ranges") != "bytes" {
				t.Fatal("checked local original bytes or download validators changed")
			}
		}
		request(t, "GET", "/api/offline/assets/"+localAsset+"/content?revision="+sha("wrong"), nil, 409)
		file, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal("synthetic local mutation open failed")
		}
		_, writeErr := file.Write([]byte("!"))
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil || os.Chtimes(name, info.ModTime(), info.ModTime()) != nil {
			t.Fatal("synthetic size-only original mutation failed")
		}
		changed, err := os.Stat(name)
		if err != nil || changed.Size() != 5 || changed.ModTime().UnixNano() != info.ModTime().UnixNano() {
			t.Fatal("local mutation did not isolate the stored size check")
		}
		request(t, "GET", url, nil, 409)
		if calls.Load() != before {
			t.Fatal("local original unexpectedly contacted the remote provider")
		}
		assertIdle(t)
	})
	// Keep this last: it closes the actual owner cache. No subsequent request
	// may use its directory descriptor, and the outer close remains idempotent.
	t.Run("shutdown_interrupts_blocked_cached_content_writer", func(t *testing.T) {
		reset(t)
		row := prepare(t, "ABCD")
		parentContext, stop := context.WithTimeout(ctx, 6*time.Second)
		defer stop()
		writer := &offlineStorageBlockedWriter{header: http.Header{}, entered: make(chan struct{}), interrupted: make(chan struct{})}
		// Release even a broken implementation's write on test failure so owner
		// cleanup cannot wait forever on the intentionally blocked response.
		defer writer.interrupt.Do(func() { close(writer.interrupted) })
		r := httptest.NewRequest("GET", contentURL(row.Digest), nil).WithContext(parentContext)
		r.Header.Set("Authorization", "Bearer "+token)
		handlerDone := make(chan bool, 1)
		go func() {
			handled := s.serveOffline(writer, r)
			writer.returned.Store(true)
			handlerDone <- handled
		}()
		offlineStorageAwait(t, writer.entered)
		s.offline.mu.Lock()
		leaseHeld := s.offline.leases[row.Digest] == 1
		s.offline.mu.Unlock()
		if !leaseHeld || calls.Load() != 1 {
			t.Fatal("blocked cached transfer did not retain its original lease")
		}
		closeDone := make(chan error, 1)
		go func() { closeDone <- s.offline.close() }()
		select {
		case handled := <-handlerDone:
			if !handled {
				t.Fatal("shutdown transfer unexpectedly delegated to Python")
			}
		case <-parentContext.Done():
			t.Fatal("cache shutdown did not interrupt the blocked content write")
		}
		select {
		case err := <-closeDone:
			if err != nil {
				t.Fatalf("cache shutdown error=%T", err)
			}
		case <-parentContext.Done():
			t.Fatal("interrupted content handler did not release its cache lease")
		}
		if writer.deadlineCalls.Load() != 1 || writer.invalidDeadline.Load() || writer.usedAfter.Load() || writer.status.Load() != 200 ||
			writer.header.Get("ETag") != `"`+row.Digest+`"` || writer.header.Get("X-Content-SHA256") != row.Digest {
			t.Fatal("shutdown did not apply one immediate deadline to the active original response")
		}
		assertIdle(t)
		if _, err := s.offline.directory.Stat(); err == nil {
			t.Fatal("cache owner close retained its directory descriptor")
		}
	})
	t.Log("TEMP-only PostgreSQL: verified prepare/GET/HEAD/Range; eviction/refresh; failed input cleanup; late source/grant gates; shared download; cancellation; hostile cache path; checked local original; blocked writer shutdown")
}
