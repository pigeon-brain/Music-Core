package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type discoveryHTTPProviderFunc func(context.Context, string, int) ([]sonicCandidate, error)

func (f discoveryHTTPProviderFunc) sonicCandidates(ctx context.Context, external string, maximum int) ([]sonicCandidate, error) {
	return f(ctx, external, maximum)
}

type discoveryHTTPProxyTrap struct{ calls atomic.Int32 }

func (p *discoveryHTTPProxyTrap) RoundTrip(r *http.Request) (*http.Response, error) {
	p.calls.Add(1)
	return &http.Response{StatusCode: 599, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"detail":"synthetic proxy trap"}`)), Request: r}, nil
}

// The owned endpoint rejects unsupported verbs without acquiring a database
// connection or contacting a compatibility provider.
func TestDiscoveryHTTPMethodNoProxy(t *testing.T) {
	upstream, _ := url.Parse("http://synthetic.invalid")
	s := newServer(nil, "synthetic-admin", upstream)
	s.discovery = &discoveryRuntime{}
	trap := &discoveryHTTPProxyTrap{}
	s.proxy.Transport = trap
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodHead} {
		t.Run(method, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			s.ServeHTTP(recorder, httptest.NewRequest(method, "/api/discovery/preview", nil))
			if recorder.Code != 405 || recorder.Header().Get("Allow") != "POST" || recorder.Header().Get("X-Music-Core-Discovery") != "go-postgresql" || recorder.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("native Preview method rejection changed")
			}
		})
	}
	if trap.calls.Load() != 0 {
		t.Fatal("Preview method rejection reached proxy")
	}
}

// Unlike a SQL-only snapshot fixture, this test crosses both production HTTP
// authentication and the provider I/O boundary. All tables are connection-local
// TEMP tables; the one pool connection keeps them through transaction commits.
func TestDiscoveryHTTPPostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_DISCOVERY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL MUSIC_GO_DISCOVERY_TEST_DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable musiccore_go_probe_ database")
	}
	cfg.MaxConns, cfg.MinConns = 1, 0
	// pgx treats zero lifetime as immediate expiration, which would discard
	// connection-local tables. Keep this fixture connection alive for the test.
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime = time.Hour, time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("disposable DB pool failed")
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("synthetic discovery SQL failed: %T", err)
		}
	}
	exec(strings.ReplaceAll(tracksFixtureSQL, "ON COMMIT DROP", "ON COMMIT PRESERVE ROWS"))
	exec(`CREATE TEMP TABLE api_tokens(digest varchar PRIMARY KEY,user_id varchar,library_ids json,revoked boolean) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE provider_mappings(instance varchar,external_id varchar,asset_id varchar) ON COMMIT PRESERVE ROWS;
CREATE TEMP TABLE playlists(id varchar PRIMARY KEY,owner_id varchar,name varchar,kind varchar,rule json,entries json,sort_by varchar,"limit" integer,version integer) ON COMMIT PRESERVE ROWS;`)
	const seedID = "00000000-0000-0000-0000-000000000100"
	const playlistID = "00000000-0000-0000-0000-000000000200"
	const requestSeed = "00000000-0000-0000-0000-000000000300"
	const token = "synthetic-discovery-http-token"
	digest := sha256.Sum256([]byte(token))
	exec(`INSERT INTO api_tokens VALUES($1,'owner','["public"]',false)`, hex.EncodeToString(digest[:]))
	reset := func() {
		t.Helper()
		exec(`UPDATE api_tokens SET revoked=false,library_ids='["public"]'::json`)
		exec(`DELETE FROM file_assets WHERE id=$1`, seedID)
		exec(`INSERT INTO file_assets SELECT $1,library_id,release_track_id,'synthetic/seed.flac',status,tags,added_at,search_text,catalog_duplicate FROM file_assets WHERE id='a'`, seedID)
		exec(`DELETE FROM catalog_index WHERE asset_id=$1`, seedID)
		exec(`INSERT INTO catalog_index SELECT $1,title,artist,album,texts FROM catalog_index WHERE asset_id='a'`, seedID)
		exec(`DELETE FROM provider_mappings`)
		exec(`INSERT INTO provider_mappings VALUES($1,'seed-before',$2),($1,'candidate-public','b'),($1,'candidate-private','p')`, discoveryInstance, seedID)
		exec(`DELETE FROM playlists`)
		exec(`INSERT INTO playlists VALUES($1,'owner','Synthetic','static',NULL,'["b"]','title',100,1)`, playlistID)
	}
	reset()
	upstream, _ := url.Parse("http://synthetic.invalid")
	s := newServer(pool, "synthetic-discovery-http-admin", upstream)
	// Exercise the production standalone validator. Retain only a proxy trap
	// to detect accidental dispatch to the historical compatibility transport.
	s.upstream = nil
	trap := &discoveryHTTPProxyTrap{}
	s.proxy.Transport = trap
	s.discovery = &discoveryRuntime{}
	var calls int
	var during func(context.Context, *pgxpool.Conn) error
	// Acquiring the sole connection inside the remote operation proves that
	// readSeeds committed and returned its connection before provider I/O.
	s.discovery.provider = discoveryHTTPProviderFunc(func(providerCtx context.Context, external string, maximum int) ([]sonicCandidate, error) {
		calls++
		if external != "seed-before" || maximum != 1000 {
			t.Error("provider received the wrong mapped seed or candidate bound")
		}
		deadline, ok := providerCtx.Deadline()
		if !ok || time.Until(deadline) > 21*time.Second {
			t.Error("provider context has no bounded deadline")
		}
		if pool.Stat().AcquiredConns() != 0 {
			t.Error("transaction remained leased at provider boundary")
		}
		acquireCtx, release := context.WithTimeout(providerCtx, 2*time.Second)
		defer release()
		conn, err := pool.Acquire(acquireCtx)
		if err != nil {
			t.Error("provider could not acquire the sole PostgreSQL connection")
			return nil, err
		}
		defer conn.Release()
		if during != nil {
			if err = during(providerCtx, conn); err != nil {
				return nil, err
			}
		}
		return []sonicCandidate{{ExternalID: "candidate-public", Similarity: 0.75}, {ExternalID: "candidate-private", Similarity: 0.99}}, nil
	})
	body := func(withPlaylist bool) []byte {
		sources := []map[string]any{{"name": "Sonic", "kind": "sonic", "seed_asset_id": seedID}}
		if withPlaylist {
			sources = append(sources, map[string]any{"name": "Playlist", "kind": "playlist", "playlist_id": playlistID})
		}
		raw, err := json.Marshal(map[string]any{"recipe": map[string]any{"sources": sources, "count": 2, "artist_gap": 0, "album_gap": 0, "exclude_recent": 0}, "seed": requestSeed})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	request := func(method, authorization, content string, raw []byte) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/discovery/preview", strings.NewReader(string(raw))).WithContext(ctx)
		r.Header.Set("Authorization", authorization)
		r.Header.Set("Content-Type", content)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Header().Get("X-Music-Core-Discovery") != "go-postgresql" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("native Preview response headers missing")
		}
		var result map[string]any
		if tracksDecode(w.Body.Bytes(), &result) != nil {
			t.Fatal("native Preview response is not a JSON object")
		}
		return w.Code, result
	}
	authorization := "Bearer " + token
	t.Run("native_success_filters_private_provider_candidate", func(t *testing.T) {
		calls, during = 0, nil
		status, result := request(http.MethodPost, authorization, "application/json", body(false))
		if status != 200 || calls != 1 || playbackInteger(result["requested"]) != 2 || playbackInteger(result["selected"]) != 1 || playbackInteger(result["shortfall"]) != 1 || result["seed"] != requestSeed || result["source"] != "Core rule and diversity policy" {
			t.Fatalf("native Preview result changed: status=%d provider_calls=%d", status, calls)
		}
		items, ok := result["items"].([]any)
		if !ok || len(items) != 1 {
			t.Fatal("accessible candidate was not selected")
		}
		item := items[0].(map[string]any)
		track := item["track"].(map[string]any)
		if track["id"] != "b" || track["library_id"] != "public" || track["path"] != "music/b.flac" || !tracksTruth(track["available"]) || item["method"] != "sonic" || item["reason"] != "Sonic" || track["metadata"].(map[string]any)["title"] != "Beta" {
			t.Fatal("selected candidate was not hydrated through native catalog")
		}
	})
	t.Run("native_rejections_never_call_provider_or_proxy", func(t *testing.T) {
		reset()
		calls, during = 0, nil
		for _, test := range []struct {
			name, method, auth, content string
			raw                         []byte
			status                      int
		}{
			{"missing_auth", "POST", "", "application/json", body(false), 401},
			{"malformed_auth", "POST", token, "application/json", body(false), 401},
			{"unknown_token", "POST", "Bearer synthetic-unknown", "application/json", body(false), 401},
			{"method", "GET", authorization, "application/json", body(false), 405},
			{"malformed_json", "POST", authorization, "application/json", []byte(`{"recipe":`), 422},
			{"missing_recipe", "POST", authorization, "application/json", []byte(`{}`), 422},
			{"unknown_field", "POST", authorization, "application/json", []byte(`{"recipe":{},"extra":true}`), 422},
			{"invalid_uuid", "POST", authorization, "application/json", []byte(`{"recipe":{},"seed":"not-uuid"}`), 422},
			{"invalid_count", "POST", authorization, "application/json", []byte(`{"recipe":{"count":0}}`), 422},
			{"unsupported_media_type", "POST", authorization, "text/plain", body(false), 422},
			{"oversized_body", "POST", authorization, "application/json", []byte(strings.Repeat(" ", (1<<20)+1)), 413},
		} {
			t.Run(test.name, func(t *testing.T) {
				status, result := request(test.method, test.auth, test.content, test.raw)
				if status != test.status || result["detail"] == nil {
					t.Fatalf("native rejection status=%d expected=%d", status, test.status)
				}
			})
		}
		if calls != 0 {
			t.Fatal("invalid HTTP input contacted provider")
		}
	})
	for _, test := range []struct {
		name, sql string
		args      []any
		playlist  bool
		status    int
		warning   string
	}{
		{"token_revoked_during_provider", `UPDATE api_tokens SET revoked=true`, nil, false, 401, ""},
		{"grants_revoked_during_provider", `UPDATE api_tokens SET library_ids='[]'::json`, nil, false, 404, ""},
		{"seed_deleted_during_provider", `DELETE FROM file_assets WHERE id=$1`, []any{seedID}, false, 404, ""},
		{"playlist_deleted_during_provider", `DELETE FROM playlists WHERE id=$1`, []any{playlistID}, true, 404, ""},
		{"playlist_owner_changed_during_provider", `UPDATE playlists SET owner_id='other' WHERE id=$1`, []any{playlistID}, true, 404, ""},
		{"seed_mapping_changed_during_provider", `UPDATE provider_mappings SET external_id='seed-after' WHERE asset_id=$1`, []any{seedID}, false, 200, "음향 추천 연결을 확인하세요"},
		{"seed_mapping_deleted_during_provider", `DELETE FROM provider_mappings WHERE asset_id=$1`, []any{seedID}, false, 200, "Navidrome에 연결되지 않았습니다"},
		{"candidate_mapping_changed_to_private_during_provider", `UPDATE provider_mappings SET asset_id='p' WHERE external_id='candidate-public'`, nil, false, 200, "접근 가능한 곡"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reset()
			calls = 0
			during = func(ctx context.Context, conn *pgxpool.Conn) error {
				_, err := conn.Exec(ctx, test.sql, test.args...)
				return err
			}
			status, result := request(http.MethodPost, authorization, "application/json", body(test.playlist))
			if status != test.status || calls != 1 {
				t.Fatalf("fresh authorization/reference result status=%d calls=%d expected=%d", status, calls, test.status)
			}
			if status == 200 {
				if playbackInteger(result["selected"]) != 0 || playbackInteger(result["shortfall"]) != 2 || len(result["items"].([]any)) != 0 {
					t.Fatal("fresh mapping check selected stale or forbidden candidates")
				}
				warnings, _ := json.Marshal(result["warnings"])
				if !strings.Contains(string(warnings), test.warning) {
					t.Fatal("changed mapping warning missing")
				}
			} else if result["detail"] == nil {
				t.Fatal("fresh authorization failure has no detail")
			}
		})
	}
	t.Run("provider_failure_is_native_shortfall", func(t *testing.T) {
		reset()
		calls = 0
		during = func(context.Context, *pgxpool.Conn) error { return errors.New("synthetic provider unavailable") }
		status, result := request(http.MethodPost, authorization, "application/json", body(false))
		if status != 200 || calls != 1 || playbackInteger(result["selected"]) != 0 || len(result["warnings"].([]any)) != 1 {
			t.Fatal("provider failure did not produce native shortfall warning")
		}
	})
	t.Run("explicit_metadata_fallback", func(t *testing.T) {
		fallbackBody := func(extra map[string]any) []byte {
			var input map[string]any
			if tracksDecode(body(false), &input) != nil {
				t.Fatal("fallback input")
			}
			recipe := input["recipe"].(map[string]any)
			recipe["sources"].([]any)[0].(map[string]any)["fallback"] = "metadata"
			for key, value := range extra {
				recipe[key] = value
			}
			raw, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			return raw
		}
		for _, mode := range []string{"unmapped", "no_provider", "provider_failure", "no_candidates", "strict", "duplicate", "rule", "no_metadata", "revoked", "mapping_changed"} {
			t.Run(mode, func(t *testing.T) {
				reset()
				calls, during = 0, nil
				provider := s.discovery.provider
				defer func() { s.discovery.provider = provider }()
				// Only Beta is available, accessible and nonduplicate. Neither
				// index text nor a private/duplicate/missing file grants a match.
				exec(`UPDATE file_assets SET tags=(tags::jsonb || '{"genre":[" Ｊ-Pop "]}'::jsonb)::json WHERE id IN ($1,'b','p','d','m')`, seedID)
				defer exec(`UPDATE file_assets SET tags=(tags::jsonb - 'genre')::json WHERE id IN ('b','p','d','m')`)
				extra := map[string]any{}
				want, statusWant := int64(1), 200
				switch mode {
				case "unmapped", "strict", "duplicate", "rule", "no_metadata":
					exec(`DELETE FROM provider_mappings WHERE asset_id=$1`, seedID)
					if mode == "strict" {
						want = 0
					}
					if mode == "duplicate" {
						exec(`UPDATE file_assets SET catalog_duplicate=true WHERE id='b'`)
						defer exec(`UPDATE file_assets SET catalog_duplicate=false WHERE id='b'`)
						want = 0
					}
					if mode == "rule" {
						extra["rule"] = map[string]any{"kind": "condition", "field": "title", "op": "eq", "value": "no match"}
						want = 0
					}
					if mode == "no_metadata" {
						exec(`UPDATE file_assets SET tags='{}'::json WHERE id=$1`, seedID)
						exec(`DELETE FROM artist_indexes WHERE asset_id=$1`, seedID)
						want = 0
					}
				case "no_provider":
					s.discovery.provider = nil
				case "provider_failure":
					during = func(context.Context, *pgxpool.Conn) error { return errors.New("synthetic unavailable") }
				case "no_candidates":
					s.discovery.provider = discoveryHTTPProviderFunc(func(context.Context, string, int) ([]sonicCandidate, error) { return nil, nil })
				case "revoked", "mapping_changed":
					want = 0
					if mode == "revoked" {
						statusWant = 401
					}
					during = func(ctx context.Context, conn *pgxpool.Conn) error {
						query := `UPDATE api_tokens SET revoked=true`
						if mode == "mapping_changed" {
							query = `UPDATE provider_mappings SET external_id='seed-after' WHERE external_id='seed-before'`
						}
						_, err := conn.Exec(ctx, query)
						return err
					}
				}
				raw := fallbackBody(extra)
				if mode == "strict" {
					raw = body(false)
				}
				status, result := request(http.MethodPost, authorization, "application/json", raw)
				if status != statusWant {
					t.Fatalf("status=%d want=%d", status, statusWant)
				}
				if status != 200 {
					return
				}
				if playbackInteger(result["selected"]) != want {
					t.Fatalf("selected=%v want=%d", result["selected"], want)
				}
				for _, value := range result["items"].([]any) {
					item := value.(map[string]any)
					if item["method"] != "metadata" || item["similarity"] != nil || item["track"].(map[string]any)["id"] != "b" {
						t.Fatal("fallback leaked a forbidden/unrelated track or invented an acoustic score")
					}
				}
			})
		}
	})
	t.Run("cancellation_reaches_provider_and_releases_pool", func(t *testing.T) {
		reset()
		input, err := parseDiscoveryPreviewInput(body(false))
		if err != nil {
			t.Fatal("synthetic preview input")
		}
		requestCtx, stop := context.WithCancel(ctx)
		defer stop()
		calls = 0
		during = func(providerCtx context.Context, conn *pgxpool.Conn) error {
			stop()
			<-providerCtx.Done()
			return providerCtx.Err()
		}
		_, err = s.previewDiscovery(requestCtx, authorization, input, nil, nil)
		if !errors.Is(err, context.Canceled) || calls != 1 {
			t.Fatal("preview ignored caller cancellation during provider I/O")
		}
		acquireCtx, done := context.WithTimeout(ctx, 2*time.Second)
		defer done()
		conn, err := pool.Acquire(acquireCtx)
		if err != nil {
			t.Fatal("canceled preview leaked the sole pool connection")
		}
		defer conn.Release()
		var n int
		if conn.QueryRow(acquireCtx, `SELECT 1`).Scan(&n) != nil || n != 1 {
			t.Fatal("pool unusable after canceled preview")
		}
	})
	t.Run("audiomuse_direct_core_ids_without_provider_mappings", func(t *testing.T) {
		for _, revoke := range []bool{false, true} {
			reset()
			exec("DELETE FROM provider_mappings")
			directCalls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				directCalls++
				if r.URL.Path != "/api/similar_tracks" || r.URL.Query().Get("item_id") != seedID ||
					r.URL.Query().Get("server") != "synthetic-core" {
					t.Error("direct provider did not receive the Core asset ID and server")
				}
				if revoke {
					exec("UPDATE api_tokens SET revoked=true")
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `[{"item_id":"b","distance":0.25},{"item_id":"p","distance":0.01}]`)
			}))
			provider, err := newAudioMuseProvider(upstream.URL, "synthetic-audiomuse-token", "synthetic-core")
			if err != nil {
				t.Fatal(err)
			}
			s.discovery = &discoveryRuntime{provider: provider, coreIDs: true}
			status, result := request(http.MethodPost, authorization, "application/json", body(false))
			provider.close()
			upstream.Close()
			if directCalls != 1 {
				t.Fatal("direct provider was not called exactly once")
			}
			if revoke {
				if status != 401 {
					t.Fatal("direct provider bypassed renewed authentication", status)
				}
				continue
			}
			if status != 200 || playbackInteger(result["selected"]) != 1 {
				t.Fatal("direct preview failed", status, result)
			}
			items := result["items"].([]any)
			if items[0].(map[string]any)["track"].(map[string]any)["id"] != "b" {
				t.Fatal("direct provider exposed an inaccessible candidate")
			}
		}
	})
	if trap.calls.Load() != 0 {
		t.Fatal("owned Preview HTTP or provider failure reached compatibility proxy")
	}
	t.Log("native HTTP/auth/validation; sole-connection provider boundary; fresh token/grants/references/mappings; provider failure and cancellation")
}
