package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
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
	"github.com/jackc/pgx/v5/pgxpool"
)

// These are actual Python core.lyrics.parse/core.remote_artwork.lyrics results.
// In particular local 1.0 and remote clamp-to-integer 0 must retain their JSON
// representations: offline hashes authenticate the Python UTF-8 response bytes.
const lyricsStorageSidecar = "[offset:-500]\n[00:02.250][00:01.00]합성 🎵\nplain tail\n[00:01.500]<>&\n"
const lyricsStorageLocalJSON = `{"source":"sidecar","synced":true,"lines":[{"time":0.5,"text":"합성 🎵"},{"time":1.0,"text":"<>&"},{"time":1.75,"text":"합성 🎵"}],"text":"합성 🎵\n<>&\n합성 🎵"}`
const lyricsStorageRemoteJSON = `{"source":"opensubsonic","synced":true,"lines":[{"time":0,"text":"first"},{"time":0.5,"text":"<>&"},{"time":0.5,"text":"tie"},{"time":1.5,"text":"later 🎵"}],"text":"later 🎵\nfirst\n<>&\ntie\nboolean time is text only\nfloat time is text only"}`
const lyricsStorageRemoteEnvelope = `{"subsonic-response":{"status":"ok","lyricsList":{"structuredLyrics":[null,{"line":"bad"},{"synced":true,"offset":-500,"line":[{"start":2000,"value":"later 🎵"},{"start":0,"value":"first"},{"start":1000,"value":"<>&"},{"start":1000,"value":"tie"},{"start":true,"value":"boolean time is text only"},{"start":1.5,"value":"float time is text only"},{"start":10,"value":123}]}]}}}`
const lyricsStorageEmptyJSON = `{"source":null,"synced":false,"lines":[],"text":""}`

type lyricsStorageGate struct {
	entered, exited chan struct{}
	enter, exit     sync.Once
}

type lyricsStoragePlan struct {
	mode, mutation string
	gate           *lyricsStorageGate
}

// Synthetic relations shadow persistent tables on a single disposable DB
// connection. The provider reacquires it before every request and mutation.
func TestLyricsStoragePostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable musiccore_go_probe_ database")
	}
	if !transcodeSupported {
		t.Skip("native checked local lyrics descriptors require Linux")
	}
	cfg.MaxConns, cfg.MinConns = 1, 0
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime = time.Hour, time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("synthetic lyrics pool failed: %T", err)
	}
	defer pool.Close()
	exec := func(t *testing.T, sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("synthetic lyrics SQL failed: %T", err)
		}
	}
	exec(t, offlineStorageFixtureSQL)
	const local = "00000000-0000-4000-8000-000000001101"
	const remote = "00000000-0000-4000-8000-000000001102"
	const pending = "00000000-0000-4000-8000-000000001103"
	const private = "00000000-0000-4000-8000-000000001104"
	const localLibrary = "00000000-0000-4000-8000-000000002101"
	const remoteLibrary = "00000000-0000-4000-8000-000000002102"
	const privateLibrary = "00000000-0000-4000-8000-000000002103"
	const token = "synthetic-lyrics-token"
	const password = "synthetic-lyrics-password"
	const external = "synthetic song:/한글 %_"
	const revision = "synthetic-lyrics-source-revision"
	remoteSHA := strings.Repeat("a", 64)
	tokenBytes := sha256.Sum256([]byte(token))
	tokenDigest := hex.EncodeToString(tokenBytes[:])
	grants, _ := json.Marshal([]string{localLibrary, remoteLibrary})
	exec(t, `INSERT INTO api_tokens VALUES($1,'owner',$2,false)`, tokenDigest, json.RawMessage(grants))
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal("synthetic lyrics root failed")
	}
	path := filepath.Join(root, "synthetic.flac")
	sidecar := filepath.Join(root, "synthetic.lrc")
	if os.WriteFile(path, []byte("WXYZ"), 0600) != nil || os.WriteFile(sidecar, []byte(lyricsStorageSidecar), 0600) != nil {
		t.Fatal("synthetic lyrics original setup failed")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal("synthetic lyrics original stat failed")
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal("synthetic lyrics root stat failed")
	}
	stat := reflect.Indirect(reflect.ValueOf(rootInfo.Sys()))
	dev, ino := stat.FieldByName("Dev"), stat.FieldByName("Ino")
	if !dev.IsValid() || !ino.IsValid() {
		t.Fatal("native synthetic lyrics root identity unavailable")
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil && !os.IsNotExist(err) {
		t.Fatal("synthetic lyrics mount identity read failed")
	}
	identity, err := originalRootIdentity(root, string(mounts), dev.Uint(), ino.Uint())
	if err != nil {
		t.Fatal("synthetic lyrics root identity failed")
	}
	sha := sha256.Sum256([]byte("WXYZ"))
	localSHA := hex.EncodeToString(sha[:])
	exec(t, `INSERT INTO libraries VALUES($1,$4,$5,'ready'),($2,'navidrome:synthetic','synthetic','ready'),($3,$4,$5,'ready')`, localLibrary, remoteLibrary, privateLibrary, root, identity)
	exec(t, `INSERT INTO file_assets VALUES($1,$5,'synthetic.flac','4',$8,$9,'available','{"codec":"FLAC"}'),
 ($2,$6,'synthetic-external','4','0','','available','{"codec":"FLAC"}'),($3,$6,'synthetic-pending','4','0','','available','{"codec":"FLAC"}'),
 ($4,$7,'synthetic.flac','4',$8,$9,'available','{"codec":"FLAC"}')`, local, remote, pending, private, localLibrary, remoteLibrary, privateLibrary, strconv.FormatInt(info.ModTime().UnixNano(), 10), localSHA)
	exec(t, `INSERT INTO remote_assets VALUES($1,$3,$4,$5),($2,$3,'synthetic-pending',$5)`, remote, pending, remoteLibrary, external, revision)
	// An old verified_at is intentionally valid for optional offline lyrics:
	// fresh=False checks revision/generation/hash/size, never the 30-day age.
	exec(t, `INSERT INTO remote_originals VALUES($1,$2,7,$3,4,0)`, remote, revision, remoteSHA)

	var calls, redirects, proxyHEAD atomic.Int32
	var plan atomic.Pointer[lyricsStoragePlan]
	plan.Store(&lyricsStoragePlan{})
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirects.Add(1)
		_, _ = io.WriteString(w, lyricsStorageRemoteEnvelope)
	}))
	defer redirectTarget.Close()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		current := plan.Load()
		if current.gate != nil {
			defer current.gate.exit.Do(func() { close(current.gate.exited) })
		}
		acquireCtx, stop := context.WithTimeout(r.Context(), time.Second)
		conn, err := pool.Acquire(acquireCtx)
		stop()
		if err != nil {
			t.Error("lyrics provider I/O retained the sole DB connection")
			http.Error(w, "synthetic DB busy", 503)
			return
		}
		conn.Release()
		if r.Method != "POST" || r.URL.Path != "/rest/getLyricsBySongId.view" || r.ParseForm() != nil ||
			r.Form.Get("id") != external && r.Form.Get("id") != "synthetic-pending" || r.Form.Get("u") != "synthetic-user" || r.Form.Get("f") != "json" {
			t.Error("lyrics did not request the exact registered provider identity")
		}
		wire := md5.Sum([]byte(password + r.Form.Get("s")))
		if len(r.Form.Get("s")) != 24 || r.Form.Get("t") != hex.EncodeToString(wire[:]) {
			t.Error("lyrics provider did not use registered credentials")
		}
		if current.mode == "redirect" {
			w.Header().Set("Location", redirectTarget.URL)
			w.WriteHeader(307)
			return
		}
		if current.mode == "status" {
			http.Error(w, "synthetic secret: "+password+" "+token+" "+r.URL.String(), 503)
			return
		}
		body := lyricsStorageRemoteEnvelope
		switch current.mode {
		case "api-error":
			body = `{"subsonic-response":{"status":"failed","error":{"code":40,"message":"` + password + `"}}}`
		case "invalid-json":
			body = `synthetic secret ` + password
		case "empty":
			body = `{"subsonic-response":{"status":"ok","lyricsList":{"structuredLyrics":[]}}}`
		case "too-large":
			body = `{"subsonic-response":{"status":"ok"},"padding":"` + strings.Repeat("x", 8<<20) + `"}`
		}
		w.Header().Set("Content-Type", "application/json")
		if current.mode == "gzip" {
			w.Header().Set("Content-Encoding", "gzip")
			encoded := gzip.NewWriter(w)
			_, _ = io.WriteString(encoded, body)
			_ = encoded.Close()
			return
		}
		if current.mode == "truncated" {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)+100))
		}
		if current.gate != nil || current.mutation != "" {
			_, _ = io.WriteString(w, body[:len(body)/2])
			w.(http.Flusher).Flush()
			if current.gate != nil {
				current.gate.enter.Do(func() { close(current.gate.entered) })
				<-r.Context().Done()
				return
			}
			mutationCtx, release := context.WithTimeout(r.Context(), 2*time.Second)
			_, err := pool.Exec(mutationCtx, current.mutation)
			release()
			if err != nil {
				t.Error("synthetic lyrics late mutation failed")
			}
			_, _ = io.WriteString(w, body[len(body)/2:])
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	defer provider.Close()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			proxyHEAD.Add(1)
			w.WriteHeader(405)
			return
		}
		http.Error(w, "unexpected synthetic lyrics fallback", 503)
	}))
	defer backend.Close()
	backendURL, _ := url.Parse(backend.URL)
	s := newServer(pool, "synthetic-lyrics-admin", backendURL)
	s.remote = newRemoteSourcesRuntime()
	s.offline, err = newOfflineCache(filepath.Join(t.TempDir(), "offline"), 1<<20)
	if err != nil {
		s.remote.close()
		t.Fatal("synthetic lyrics activation failed")
	}
	defer func() { _ = s.offline.close(); s.remote.close() }()
	key := fernet.Key(sha256.Sum256(append([]byte("music-core:source-credentials:v1\x00"), s.mediaSecret...)))
	plain, _ := json.Marshal([]string{remoteLibrary, password})
	credential, err := fernet.EncryptAndSign(plain, &key)
	if err != nil {
		t.Fatal("synthetic lyrics credential seal failed")
	}
	exec(t, `INSERT INTO remote_sources VALUES($1,'navidrome',$2,'synthetic-user',$3,true,7)`, remoteLibrary, provider.URL, string(credential))
	host := httptest.NewServer(s)
	defer host.Close()
	client := host.Client()
	client.Timeout = 8 * time.Second
	normalPath := func(id string) string { return "/api/assets/" + id + "/lyrics" }
	offlinePath := func(id, digest string) string { return "/api/offline/assets/" + id + "/lyrics?revision=" + digest }
	request := func(t *testing.T, method, path, auth string, status int) ([]byte, http.Header) {
		t.Helper()
		r, _ := http.NewRequestWithContext(ctx, method, host.URL+path, nil)
		r.Header.Set("Authorization", "Bearer "+auth)
		response, err := client.Do(r)
		if err != nil {
			t.Fatalf("synthetic lyrics HTTP failed: %T", err)
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != status {
			t.Fatalf("lyrics status=%d expected=%d read_error=%t", response.StatusCode, status, err != nil)
		}
		for _, secret := range []string{token, password, string(credential), provider.URL, root} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatal("lyrics disclosed credentials or private locations")
			}
		}
		if status == 200 && response.Header.Get("Cache-Control") != "private, no-store" {
			t.Fatal("lyrics privacy header changed")
		}
		return raw, response.Header.Clone()
	}
	assertLyrics := func(t *testing.T, path, expected string, offline bool) {
		t.Helper()
		raw, header := request(t, "GET", path, token, 200)
		if offline {
			if string(raw) != expected {
				t.Fatal("offline lyrics bytes differ from actual Python golden")
			}
			hash := sha256.Sum256(raw)
			digest := hex.EncodeToString(hash[:])
			if header.Get("X-Content-SHA256") != digest || header.Get("ETag") != `"`+digest+`"` || header.Get("X-Content-Type-Options") != "nosniff" {
				t.Fatal("offline lyrics byte validators changed")
			}
		} else {
			var got, want any
			if json.Unmarshal(raw, &got) != nil || json.Unmarshal([]byte(expected), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Fatal("normal lyrics differ from actual Python golden")
			}
			if header.Get("X-Content-SHA256") != "" || header.Get("ETag") != "" {
				t.Fatal("normal lyrics gained offline validators")
			}
		}
	}
	reset := func(t *testing.T) {
		t.Helper()
		plan.Store(&lyricsStoragePlan{})
		exec(t, `UPDATE api_tokens SET revoked=false,library_ids=$1`, json.RawMessage(grants))
		exec(t, `UPDATE remote_sources SET enabled=true,generation=7,credential=$1`, string(credential))
		exec(t, `UPDATE remote_assets SET revision=$1,external_id=$2 WHERE asset_id=$3`, revision, external, remote)
		exec(t, `UPDATE libraries SET status='ready'`)
		exec(t, `UPDATE file_assets SET status='available'`)
		exec(t, `INSERT INTO remote_originals VALUES($1,$2,7,$3,4,0) ON CONFLICT(asset_id) DO UPDATE SET source_revision=excluded.source_revision,source_generation=7,sha256=excluded.sha256,size=4,verified_at=0`, remote, revision, remoteSHA)
	}

	t.Run("local_normal_and_offline_exact_bytes", func(t *testing.T) {
		assertLyrics(t, normalPath(local), lyricsStorageLocalJSON, false)
		assertLyrics(t, offlinePath(local, localSHA), lyricsStorageLocalJSON, true)
		if calls.Load() != 0 {
			t.Fatal("local lyrics contacted remote provider")
		}
	})
	t.Run("remote_normal_and_old_verified_offline_exact_bytes", func(t *testing.T) {
		assertLyrics(t, normalPath(remote), lyricsStorageRemoteJSON, false)
		assertLyrics(t, offlinePath(remote, remoteSHA), lyricsStorageRemoteJSON, true)
		if calls.Load() != 2 {
			t.Fatal("remote lyrics transport call count changed")
		}
	})
	t.Run("normal_pending_allowed_offline_unverified_and_wrong_hash_409", func(t *testing.T) {
		assertLyrics(t, normalPath(pending), lyricsStorageRemoteJSON, false)
		before := calls.Load()
		request(t, "GET", offlinePath(pending, remoteSHA), token, 409)
		request(t, "GET", offlinePath(remote, strings.Repeat("b", 64)), token, 409)
		request(t, "GET", offlinePath(local, strings.Repeat("b", 64)), token, 409)
		if calls.Load() != before {
			t.Fatal("invalid offline revision performed provider I/O")
		}
	})
	t.Run("offline_current_generation_revision_and_source_validation", func(t *testing.T) {
		for _, mutation := range []string{`UPDATE remote_sources SET generation=8`, `UPDATE remote_originals SET source_revision='old'`, `UPDATE remote_sources SET enabled=false`, `UPDATE remote_sources SET credential='synthetic-invalid-seal'`} {
			reset(t)
			exec(t, mutation)
			before := calls.Load()
			request(t, "GET", offlinePath(remote, remoteSHA), token, 409)
			if calls.Load() != before {
				t.Fatal("invalid current source requested lyrics")
			}
		}
		reset(t)
	})
	t.Run("private_missing_and_revoked_references", func(t *testing.T) {
		before := calls.Load()
		request(t, "GET", normalPath(private), token, 404)
		request(t, "GET", offlinePath(private, localSHA), token, 404)
		request(t, "GET", normalPath("missing-synthetic"), token, 404)
		exec(t, `UPDATE api_tokens SET revoked=true`)
		request(t, "GET", normalPath(remote), token, 401)
		request(t, "GET", offlinePath(remote, remoteSHA), token, 401)
		reset(t)
		if calls.Load() != before {
			t.Fatal("unauthorized lyrics performed provider I/O")
		}
	})
	t.Run("provider_empty_and_sanitized_failures_no_redirect", func(t *testing.T) {
		plan.Store(&lyricsStoragePlan{mode: "gzip"})
		assertLyrics(t, normalPath(remote), lyricsStorageRemoteJSON, false)
		assertLyrics(t, offlinePath(remote, remoteSHA), lyricsStorageRemoteJSON, true)
		plan.Store(&lyricsStoragePlan{mode: "empty"})
		assertLyrics(t, normalPath(remote), lyricsStorageEmptyJSON, false)
		for _, mode := range []string{"status", "api-error", "invalid-json", "truncated", "redirect", "too-large"} {
			plan.Store(&lyricsStoragePlan{mode: mode})
			request(t, "GET", normalPath(remote), token, 502)
			request(t, "GET", offlinePath(remote, remoteSHA), token, 502)
		}
		if redirects.Load() != 0 {
			t.Fatal("lyrics followed provider redirect")
		}
		reset(t)
	})
	// Post-I/O auth and source-state checks intentionally strengthen Python's
	// single pre-request lookup. Changes are committed before the final body byte.
	t.Run("late_auth_and_source_changes_reject_results", func(t *testing.T) {
		for _, test := range []struct {
			name, sql string
			status    int
		}{
			{"revoke", `UPDATE api_tokens SET revoked=true`, 401},
			{"scope", `UPDATE api_tokens SET library_ids='[]'`, 404},
			{"generation", `UPDATE remote_sources SET generation=8`, 409},
			{"revision", `UPDATE remote_assets SET revision='new'`, 409},
			{"external", `UPDATE remote_assets SET external_id='new'`, 409},
			{"disabled", `UPDATE remote_sources SET enabled=false`, 409},
			{"library", `UPDATE libraries SET status='unavailable'`, 409},
			{"asset", `UPDATE file_assets SET status='missing'`, 409},
		} {
			t.Run(test.name, func(t *testing.T) {
				for _, path := range []string{normalPath(remote), offlinePath(remote, remoteSHA)} {
					reset(t)
					plan.Store(&lyricsStoragePlan{mutation: test.sql})
					request(t, "GET", path, token, test.status)
				}
			})
		}
		reset(t)
	})
	t.Run("offline_verification_rechecked_after_network", func(t *testing.T) {
		for _, mutation := range []string{`DELETE FROM remote_originals`, `UPDATE remote_originals SET sha256=repeat('b',64)`, `UPDATE remote_originals SET source_generation=8`} {
			reset(t)
			plan.Store(&lyricsStoragePlan{mutation: mutation})
			request(t, "GET", offlinePath(remote, remoteSHA), token, 409)
		}
		reset(t)
	})
	t.Run("HEAD_remains_proxy_405_gate", func(t *testing.T) {
		before := calls.Load()
		request(t, "HEAD", normalPath(remote), token, 405)
		request(t, "HEAD", offlinePath(remote, remoteSHA), token, 405)
		if calls.Load() != before || proxyHEAD.Load() != 2 {
			t.Fatal("HEAD native/provider gate changed")
		}
	})
	t.Run("client_cancellation_stops_provider_and_releases_connection", func(t *testing.T) {
		gate := &lyricsStorageGate{entered: make(chan struct{}), exited: make(chan struct{})}
		plan.Store(&lyricsStoragePlan{gate: gate})
		requestCtx, stop := context.WithTimeout(ctx, 6*time.Second)
		defer stop()
		r, _ := http.NewRequestWithContext(requestCtx, "GET", host.URL+normalPath(remote), nil)
		r.Header.Set("Authorization", "Bearer "+token)
		done := make(chan error, 1)
		go func() {
			response, err := client.Do(r)
			if response != nil {
				_ = response.Body.Close()
			}
			done <- err
		}()
		select {
		case <-gate.entered:
		case <-requestCtx.Done():
			t.Fatal("lyrics cancellation did not reach provider barrier")
		}
		stop()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("cancelled lyrics request succeeded")
			}
		case <-time.After(4 * time.Second):
			t.Fatal("cancelled lyrics client did not finish")
		}
		select {
		case <-gate.exited:
		case <-time.After(4 * time.Second):
			t.Fatal("lyrics cancellation did not close upstream request")
		}
		acquireCtx, release := context.WithTimeout(ctx, 2*time.Second)
		defer release()
		conn, err := pool.Acquire(acquireCtx)
		if err != nil {
			t.Fatal("lyrics cancellation leaked DB connection")
		}
		conn.Release()
		reset(t)
	})
	t.Run("sidecar_change_and_symlink_rejection", func(t *testing.T) {
		if os.WriteFile(sidecar, []byte("합성 새 가사"), 0600) != nil {
			t.Fatal("synthetic sidecar edit failed")
		}
		fresh := `{"source":"sidecar","synced":false,"lines":[],"text":"합성 새 가사"}`
		assertLyrics(t, normalPath(local), fresh, false)
		assertLyrics(t, offlinePath(local, localSHA), fresh, true)
		if os.Remove(sidecar) != nil {
			t.Fatal("synthetic sidecar removal failed")
		}
		outside := filepath.Join(t.TempDir(), "outside.lrc")
		if os.WriteFile(outside, []byte("MUST NOT READ"), 0600) != nil || os.Symlink(outside, sidecar) != nil {
			t.Fatal("synthetic sidecar symlink setup failed")
		}
		assertLyrics(t, normalPath(local), lyricsStorageEmptyJSON, false)
		assertLyrics(t, offlinePath(local, localSHA), lyricsStorageEmptyJSON, true)
	})
	t.Run("normal_current_file_allowed_offline_changed_original_rejected", func(t *testing.T) {
		if os.Remove(sidecar) != nil || os.WriteFile(sidecar, []byte(lyricsStorageSidecar), 0600) != nil {
			t.Fatal("synthetic sidecar restore failed")
		}
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal("synthetic original mutation open failed")
		}
		_, writeErr := file.WriteString("!")
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil || os.Chtimes(path, info.ModTime(), info.ModTime()) != nil {
			t.Fatal("synthetic original mutation failed")
		}
		assertLyrics(t, normalPath(local), lyricsStorageLocalJSON, false)
		request(t, "GET", offlinePath(local, localSHA), token, 409)
	})
}
