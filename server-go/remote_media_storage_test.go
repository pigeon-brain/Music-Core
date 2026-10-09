package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fernet/fernet-go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Synthetic sources shadow the persistent schema on one disposable connection.
// Reacquiring that connection in the upstream handler verifies that playback
// releases its transaction before any provider network I/O.
func TestRemoteMediaPostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable musiccore_go_probe_ database")
	}
	cfg.MaxConns, cfg.MinConns = 1, 0
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime = time.Hour, time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("disposable remote pool failed")
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("synthetic remote SQL failed: %T", err)
		}
	}
	exec(strings.ReplaceAll(tracksFixtureSQL, "ON COMMIT DROP", "ON COMMIT PRESERVE ROWS"))
	exec(playbackAutoDJRefillFixtureSQL)
	exec(`ALTER TABLE libraries ADD root text DEFAULT 'navidrome:synthetic', ADD root_identity text DEFAULT '';
ALTER TABLE file_assets ADD size varchar DEFAULT '4', ADD mtime_ns varchar DEFAULT '0', ADD content_hash varchar DEFAULT '';
CREATE TEMP TABLE remote_assets(asset_id varchar PRIMARY KEY,source_id varchar,external_id varchar,revision varchar) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE remote_sources(library_id varchar PRIMARY KEY,kind varchar,url text,username varchar,credential text,enabled boolean,generation integer) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE stream_preferences(owner_id varchar,profile_id varchar,version integer,preferences json) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE remote_originals(asset_id varchar PRIMARY KEY,source_revision varchar,source_generation bigint,sha256 varchar,size bigint,verified_at double precision) ON COMMIT PRESERVE ROWS;
UPDATE file_assets SET tags=tags || '{"codec":"FLAC","duration":2.5,"remote_original":true}'::jsonb WHERE id='a';`)
	const token = "synthetic-remote-media-token"
	const password = "synthetic-password-only"
	digest := sha256.Sum256([]byte(token))
	credentialID := hex.EncodeToString(digest[:])
	exec(`INSERT INTO api_tokens VALUES($1,'owner','["public"]',false)`, credentialID)
	var calls atomic.Int32
	var truncate atomic.Bool
	var original atomic.Value
	original.Store([]byte("ABCD"))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		acquireCtx, release := context.WithTimeout(r.Context(), time.Second)
		defer release()
		conn, err := pool.Acquire(acquireCtx)
		if err != nil {
			t.Error("provider called while transaction held the sole DB connection")
			http.Error(w, "synthetic busy", 503)
			return
		}
		conn.Release()
		if r.Method != "POST" || r.URL.Path != "/rest/stream.view" || r.ParseForm() != nil ||
			r.Form.Get("format") != "raw" || r.Form.Get("id") != "synthetic song:/external" || r.Form.Get("u") != "synthetic-user" {
			t.Error("remote original request changed")
		}
		w.Header().Set("Content-Type", "audio/flac")
		w.Header().Set("Accept-Ranges", "bytes")
		data := original.Load().([]byte)
		if r.Header.Get("Range") == "bytes=1-2" {
			w.Header().Set("Content-Length", "2")
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 1-2/%d", len(data)))
			w.WriteHeader(206)
			_, _ = io.WriteString(w, "BC")
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		if truncate.Load() {
			_, _ = io.WriteString(w, "AB")
		} else {
			_, _ = w.Write(data)
		}
	}))
	defer upstream.Close()
	backend, _ := url.Parse("http://127.0.0.1:1")
	s := newServer(pool, "synthetic-admin", backend)
	s.remote = newRemoteSourcesRuntime()
	runtime := &playbackRuntime{}
	if err := s.startPlaybackOwner(ctx, runtime); err != nil {
		t.Fatal("isolated playback owner startup failed")
	}
	defer runtime.close()
	key := fernet.Key(sha256.Sum256(append([]byte("music-core:source-credentials:v1\x00"), s.mediaSecret...)))
	plain, _ := json.Marshal([]string{"public", password})
	sealed, err := fernet.EncryptAndSign(plain, &key)
	if err != nil {
		t.Fatal("synthetic credential seal failed")
	}
	exec(`INSERT INTO remote_sources VALUES('public','navidrome',$1,'synthetic-user',$2,true,1)`, upstream.URL, string(sealed))
	exec(`INSERT INTO remote_assets VALUES('a','public','synthetic song:/external','synthetic-revision')`)
	const session = "00000000-0000-0000-0000-000000005001"
	const entry = "00000000-0000-0000-0000-000000005002"
	const playback = "00000000-0000-0000-0000-000000005003"
	row := playbackNewRow(session, "owner", "Synthetic remote", playback, time.Now())
	row["queue"] = []map[string]any{{"id": entry, "asset_id": "a"}}
	row["current_entry_id"], row["desired_state"] = entry, "playing"
	row["output_id"], row["output_generation"] = "00000000-0000-0000-0000-000000005004", int64(2)
	row["lease_digest"], row["lease_until"] = playbackLeaseDigest("synthetic-lease"), float64(time.Now().Unix()+3600)
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil || playbackInsertSession(ctx, tx, row) != nil || tx.Commit(ctx) != nil {
		t.Fatal("synthetic remote session insert failed")
	}
	host := httptest.NewServer(s)
	defer host.Close()
	client := host.Client()
	client.Timeout = 4 * time.Second
	request := func(method, path, rangeValue string, expected int) ([]byte, map[string]any) {
		t.Helper()
		r, _ := http.NewRequest(method, host.URL+path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		if rangeValue != "" {
			r.Header.Set("Range", rangeValue)
		}
		response, err := client.Do(r)
		if err != nil {
			t.Fatalf("synthetic remote HTTP failed: %T", err)
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != expected {
			t.Fatalf("remote HTTP status=%d expected=%d read=%T", response.StatusCode, expected, err)
		}
		if strings.Contains(string(raw), password) || strings.Contains(string(raw), upstream.URL) {
			t.Fatal("provider credentials or destination disclosed")
		}
		var values map[string]any
		if strings.HasPrefix(response.Header.Get("Content-Type"), "application/json") {
			_ = tracksDecode(raw, &values)
		}
		return raw, values
	}
	t.Run("direct-original", func(t *testing.T) {
		raw, _ := request("GET", "/api/assets/a/stream", "", 200)
		if string(raw) != "ABCD" {
			t.Fatal("original bytes changed")
		}
	})
	_, issued := request("POST", "/api/assets/a/playback-ticket", "", 200)
	issuedURL, ok := issued["url"].(string)
	if !ok {
		t.Fatal("direct remote ticket missing")
	}
	request("HEAD", issuedURL, "", 200)
	raw, _ := request("GET", issuedURL, "bytes=1-2", 206)
	if string(raw) != "BC" {
		t.Fatal("partial bytes changed")
	}
	body := map[string]any{"generation": json.Number("2"), "lease_token": "synthetic-lease", "start": json.Number("0")}
	current, err := s.playbackCurrentTicket(ctx, "Bearer "+token, session, body, &runtime.quality, true)
	if err != nil {
		t.Fatalf("native remote current ticket failed: %T", err)
	}
	if current["offline_current"] != nil {
		t.Fatal("unverified remote bytes became eligible for automatic offline playback")
	}
	verifiedHash := strings.Repeat("a", 64)
	exec(`INSERT INTO remote_originals SELECT remote.asset_id,remote.revision,source.generation,$1,4,$2 FROM remote_assets remote JOIN remote_sources source ON source.library_id=remote.source_id WHERE remote.asset_id='a'`, verifiedHash, float64(time.Now().Unix()))
	verified, err := s.playbackCurrentTicket(ctx, "Bearer "+token, session, body, &runtime.quality, true)
	if err != nil {
		t.Fatal(err)
	}
	if resource, ok := verified["offline_current"].(map[string]any); !ok || resource["sha256"] != verifiedHash {
		t.Fatal("verified remote original identity was lost")
	}
	exec(`UPDATE remote_originals SET source_generation=source_generation+1 WHERE asset_id='a'`)
	stale, err := s.playbackCurrentTicket(ctx, "Bearer "+token, session, body, &runtime.quality, true)
	if err != nil || stale["offline_current"] != nil {
		t.Fatal("stale remote original was accepted", err)
	}
	exec(`DELETE FROM remote_originals`)
	currentURL, ok := current["url"].(string)
	if !ok || current["cache_current"] != nil || len(current["cache_next"].([]any)) != 0 {
		t.Fatal("remote current ticket/cache contract changed")
	}
	request("GET", currentURL, "bytes=1-2", 206)
	checks := []struct {
		name, sql string
		status    int
		restore   string
	}{
		{"source-disabled", `UPDATE remote_sources SET enabled=false`, 409, `UPDATE remote_sources SET enabled=true`},
		{"credential-damaged", `UPDATE remote_sources SET credential='damaged'`, 409, ""},
		{"revision-changed", `UPDATE remote_assets SET revision='changed'`, 409, `UPDATE remote_assets SET revision='synthetic-revision'`},
		{"file-missing", `UPDATE file_assets SET status='missing' WHERE id='a'`, 409, `UPDATE file_assets SET status='available' WHERE id='a'`},
		{"library-unavailable", `UPDATE libraries SET status='unavailable' WHERE id='public'`, 409, `UPDATE libraries SET status='ready' WHERE id='public'`},
		{"token-revoked", `UPDATE api_tokens SET revoked=true`, 403, `UPDATE api_tokens SET revoked=false`},
		{"grant-removed", `UPDATE api_tokens SET library_ids='[]'`, 403, `UPDATE api_tokens SET library_ids='["public"]'`},
		{"lease-expired", `UPDATE playback_sessions SET lease_until=0`, 409, ""},
		{"generation-changed", `UPDATE playback_sessions SET output_generation=3`, 409, `UPDATE playback_sessions SET output_generation=2`},
		{"current-entry-changed", `UPDATE playback_sessions SET current_entry_id=NULL`, 409, ""},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			before := calls.Load()
			exec(check.sql)
			request("GET", currentURL, "", check.status)
			if calls.Load() != before {
				t.Fatal("rejected ticket reached provider")
			}
			if check.restore != "" {
				exec(check.restore)
			} else {
				switch check.name {
				case "credential-damaged":
					exec(`UPDATE remote_sources SET credential=$1`, string(sealed))
				case "lease-expired":
					exec(`UPDATE playback_sessions SET lease_until=$1`, row["lease_until"])
				case "current-entry-changed":
					exec(`UPDATE playback_sessions SET current_entry_id=$1`, entry)
				}
			}
		})
	}
	t.Run("ticket-source-error-status", func(t *testing.T) {
		exec(`UPDATE remote_sources SET enabled=false`)
		defer exec(`UPDATE remote_sources SET enabled=true`)
		_, err := s.playbackCurrentTicket(ctx, "Bearer "+token, session, body, &runtime.quality, true)
		w := httptest.NewRecorder()
		writeCoreFailure(w, httptest.NewRequest("POST", "/", nil), err, "synthetic")
		if w.Code != 409 {
			t.Fatal("source error lost its native HTTP status")
		}
	})
	t.Run("missing-encoder-never-raw", func(t *testing.T) {
		claims := mediaClaims{Asset: "a", Auth: credentialID, Expires: float64(time.Now().Unix() + 60), Stream: json.RawMessage(`{"profile":{"codec":"mp3"},"start":0}`)}
		ticket, _ := s.encodeMediaTicket(claims)
		before := calls.Load()
		request("GET", "/api/media/a?ticket="+ticket, "", 503)
		if calls.Load() != before {
			t.Fatal("unsupported conversion silently served raw")
		}
	})
	t.Run("truncation-aborts-response", func(t *testing.T) {
		truncate.Store(true)
		defer truncate.Store(false)
		r, _ := http.NewRequest("GET", host.URL+currentURL, nil)
		response, err := client.Do(r)
		if err != nil {
			return
		} // Server may abort before flushing headers.
		defer response.Body.Close()
		bytes, err := io.ReadAll(response.Body)
		if err == nil || strings.Contains(string(bytes), "detail") {
			t.Fatal("truncated audio became a complete or JSON response")
		}
	})
	request("GET", currentURL, "", 200)
	if transcodeSupported && os.Getenv("MUSIC_GO_TRANSCODE_TEST_FFMPEG") != "" {
		t.Run("native-remote-conversion-ticket", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "synthetic.wav")
			transcodeWriteWAV(t, path)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal("synthetic WAV read failed")
			}
			original.Store(data)
			exec(`UPDATE file_assets SET size=$1,tags=tags || '{"codec":"WAV","duration":2,"sample_rate":44100,"bit_depth":16,"channels":2}'::jsonb WHERE id='a'`, strconv.Itoa(len(data)))
			exec(`INSERT INTO stream_preferences VALUES('owner',$1,1,'{"mode":"custom","custom_kbps":96}')`, row["output_id"])
			encoder, err := newTranscoder(transcodeConfig{Directory: filepath.Join(t.TempDir(), "cache"), Binary: os.Getenv("MUSIC_GO_TRANSCODE_TEST_FFMPEG"), CacheBytes: 16 << 20})
			if err != nil {
				t.Fatal("synthetic native encoder init failed")
			}
			runtime.transcode = encoder
			body["start"] = json.Number("0.125")
			body["context"] = map[string]any{"profile_id": row["output_id"], "network": "unmetered", "route": "speaker"}
			converted, err := s.playbackCurrentTicket(ctx, "Bearer "+token, session, body, &runtime.quality, true)
			if err != nil {
				t.Fatalf("native remote conversion ticket failed: %T", err)
			}
			stream := converted["stream"].(map[string]any)
			profile, ok := stream["profile"].(map[string]any)
			if !ok || profile["codec"] != "mp3" || playbackQualityNumber(stream["start"]) != .125 {
				t.Fatal("native remote policy/offset mismatch")
			}
			path = converted["url"].(string)
			before := calls.Load()
			encoded, _ := request("GET", path, "", 200)
			if len(encoded) < 100 || bytes.Equal(encoded, data) || calls.Load() != before+1 {
				t.Fatal("native remote ticket served raw/empty or refetched input")
			}
			part, _ := request("GET", path, "bytes=0-15", 206)
			if !bytes.Equal(part, encoded[:16]) {
				t.Fatal("completed native remote Range changed bytes")
			}
			request("HEAD", path, "", 200)
			if calls.Load() != before+1 || encoder.started != 1 {
				t.Fatal("completed remote conversion fetched or encoded again")
			}
			exec(`UPDATE remote_sources SET enabled=false`)
			request("GET", path, "", 409)
			exec(`UPDATE remote_sources SET enabled=true`)
			if calls.Load() != before+1 {
				t.Fatal("cached conversion bypassed current source authorization")
			}
		})
	}
}
