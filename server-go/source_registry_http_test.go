//go:build linux

package main

import (
	"bytes"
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
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type sourceRegistryContract struct {
	Library  string           `json:"library_id"`
	Secret   string           `json:"secret"`
	Username string           `json:"username"`
	Old      string           `json:"old_password"`
	New      string           `json:"new_password"`
	Sealed   string           `json:"sealed_old_password"`
	Listing  []map[string]any `json:"listing"`
	Cases    []struct {
		Name    string          `json:"name"`
		Body    json.RawMessage `json:"body"`
		Initial struct {
			Name       string  `json:"name"`
			Enabled    bool    `json:"enabled"`
			Generation int     `json:"generation"`
			Credential string  `json:"credential"`
			Scan       *string `json:"scan"`
			Missing    bool    `json:"missing"`
		} `json:"initial"`
		Provider string `json:"provider"`
		Status   int    `json:"status"`
		JSON     any    `json:"json"`
		Calls    int32  `json:"provider_calls"`
		After    any    `json:"after"`
	} `json:"cases"`
}

func TestSourceRegistryPostgres(t *testing.T) {
	dsn := os.Getenv("MUSIC_GO_REMOTE_MEDIA_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.ConnConfig.Database, "musiccore_go_probe_") {
		t.Fatal("requires disposable database")
	}
	const schema = "probe_source_registry"
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.MaxConns, cfg.MinConns = 4, 0
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("pool: %T", err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("synthetic SQL: %T", err)
		}
	}
	exec(`CREATE SCHEMA ` + schema)
	defer pool.Exec(context.Background(), `DROP SCHEMA `+schema+` CASCADE`)
	exec(`CREATE TABLE libraries(id text PRIMARY KEY,name text NOT NULL CHECK(name<>'reject-write'),status text NOT NULL DEFAULT 'complete',last_scan text,scan_report jsonb NOT NULL DEFAULT '{}');
	CREATE TABLE remote_sources(library_id text PRIMARY KEY REFERENCES libraries(id),kind text NOT NULL DEFAULT 'navidrome',url text NOT NULL,username text NOT NULL,credential text NOT NULL,enabled boolean NOT NULL,generation integer NOT NULL);
	CREATE TABLE api_tokens(digest text PRIMARY KEY,user_id text,library_ids jsonb,revoked boolean NOT NULL);
	CREATE TABLE scan_jobs(id text PRIMARY KEY,library_id text,status text);`)
	var fixture sourceRegistryContract
	raw, err := os.ReadFile("source_registry_contract_fixture.json")
	if err != nil || json.Unmarshal(raw, &fixture) != nil {
		t.Fatal("actual Python fixture")
	}
	var calls, fallback atomic.Int32
	var checkIdle atomic.Bool
	checkIdle.Store(true)
	var mode atomic.Value
	mode.Store("ok")
	var hook atomic.Value
	hook.Store(func(*http.Request) {})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/music/rest/ping.view" || r.URL.RawQuery != "" {
			t.Error("provider request path or credential URL")
		}
		if r.ParseForm() != nil {
			t.Error("provider form")
		}
		salt := r.Form.Get("s")
		oldDigest, newDigest := md5.Sum([]byte(fixture.Old+salt)), md5.Sum([]byte(fixture.New+salt))
		if len(salt) != 24 || r.Form.Get("u") != fixture.Username || (r.Form.Get("t") != hex.EncodeToString(oldDigest[:]) && r.Form.Get("t") != hex.EncodeToString(newDigest[:])) || r.Form.Get("p") != "" {
			t.Error("provider credential contract")
		}
		if checkIdle.Load() && pool.Stat().AcquiredConns() != 0 {
			t.Error("DB connection held during network probe")
		}
		hook.Load().(func(*http.Request))(r)
		switch mode.Load().(string) {
		case "denied":
			io.WriteString(w, `{"subsonic-response":{"status":"failed","error":{"code":40,"message":"synthetic-private-detail"}}}`)
		case "http-error":
			w.WriteHeader(503)
		case "invalid-json":
			io.WriteString(w, `not JSON`)
		default:
			io.WriteString(w, `{"subsonic-response":{"status":"ok","version":"1.16.1"}}`)
		}
	}))
	defer provider.Close()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fallback.Add(1); w.WriteHeader(599) }))
	defer backend.Close()
	upstream, _ := url.Parse(backend.URL)
	s := newServer(pool, "synthetic-registry-admin", upstream)
	s.mediaSecret = []byte(fixture.Secret)
	s.remote = newRemoteSourcesRuntime()
	defer s.remote.close()
	web := httptest.NewServer(s)
	defer web.Close()
	client := &http.Client{Timeout: 10 * time.Second}
	request := func(method, path, auth string, body []byte) (int, any, http.Header) {
		r, _ := http.NewRequest(method, web.URL+path, bytes.NewReader(body))
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		response, err := client.Do(r)
		if err != nil {
			t.Errorf("HTTP: %T", err)
			return 0, nil, nil
		}
		defer response.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		var value any
		if json.Unmarshal(raw, &value) != nil {
			t.Errorf("invalid Go JSON response status=%d", response.StatusCode)
		}
		if bytes.Contains(raw, []byte(fixture.New)) || bytes.Contains(raw, []byte(fixture.Old)) || bytes.Contains(raw, []byte("synthetic-private-detail")) {
			t.Error("response credential disclosure")
		}
		return response.StatusCode, value, response.Header
	}
	path := "/api/sources/" + fixture.Library
	const admin = "synthetic-registry-admin"
	seed := func() {
		exec(`DELETE FROM scan_jobs;DELETE FROM remote_sources;DELETE FROM libraries;DELETE FROM api_tokens`)
		exec(`INSERT INTO libraries(id,name,last_scan,scan_report) VALUES($1,'Synthetic source','2026-10-06T00:00:00+00:00','{"status":"complete","added":2}')`, fixture.Library)
		exec(`INSERT INTO remote_sources(library_id,url,username,credential,enabled,generation) VALUES($1,$2,$3,$4,true,3)`, fixture.Library, provider.URL+"/music", fixture.Username, fixture.Sealed)
		calls.Store(0)
		mode.Store("ok")
		hook.Store(func(*http.Request) {})
	}
	state := func() any {
		var name, credential string
		var enabled bool
		var generation int
		err := pool.QueryRow(ctx, `SELECT l.name,s.credential,s.enabled,s.generation FROM remote_sources s JOIN libraries l ON l.id=s.library_id WHERE s.library_id=$1`, fixture.Library).Scan(&name, &credential, &enabled, &generation)
		if err != nil {
			return nil
		}
		kind := "bad"
		if password, err := remoteSourcePassword(s.mediaSecret, fixture.Library, credential); err == nil {
			if password == fixture.Old {
				kind = "old"
			} else if password == fixture.New {
				kind = "new"
			} else {
				kind = "unexpected"
			}
		} else if credential == "" {
			kind = "none"
		}
		return map[string]any{"name": name, "enabled": enabled, "generation": float64(generation), "password_kind": kind}
	}
	for _, test := range fixture.Cases {
		t.Run(test.Name, func(t *testing.T) {
			seed()
			if test.Initial.Missing {
				exec(`DELETE FROM remote_sources;DELETE FROM libraries`)
			} else {
				credential := fixture.Sealed
				if test.Initial.Credential == "bad" {
					credential = "invalid"
				} else if test.Initial.Credential == "none" {
					credential = ""
				}
				exec(`UPDATE libraries SET name=$2 WHERE id=$1`, fixture.Library, test.Initial.Name)
				exec(`UPDATE remote_sources SET enabled=$2,generation=$3,credential=$4 WHERE library_id=$1`, fixture.Library, test.Initial.Enabled, test.Initial.Generation, credential)
				if test.Initial.Scan != nil {
					exec(`INSERT INTO scan_jobs VALUES('job',$1,$2)`, fixture.Library, *test.Initial.Scan)
				}
			}
			mode.Store(test.Provider)
			status, value, headers := request("PUT", path, admin, test.Body)
			if status != test.Status || !reflect.DeepEqual(value, test.JSON) || !reflect.DeepEqual(state(), test.After) || calls.Load() != test.Calls {
				t.Errorf("contract status=%d expected=%d body=%v state=%v expected-state=%v calls=%d expected=%d", status, test.Status, value, state(), test.After, calls.Load(), test.Calls)
			}
			if headers.Get("Cache-Control") != "no-store" {
				t.Error("no-store")
			}
		})
	}
	t.Run("listing-and-admin-boundary", func(t *testing.T) {
		seed()
		status, value, _ := request("GET", "/api/sources", admin, nil)
		fixture.Listing[0]["url"] = provider.URL + "/music"
		expectedRaw, _ := json.Marshal(fixture.Listing)
		var expected any
		json.Unmarshal(expectedRaw, &expected)
		if status != 200 || !reflect.DeepEqual(value, expected) {
			t.Error("actual Python list contract")
		}
		digest := sha256.Sum256([]byte("synthetic-owner-nonadmin"))
		exec(`INSERT INTO api_tokens VALUES($1,'owner','[]',false)`, hex.EncodeToString(digest[:]))
		for _, method := range []string{"GET", "PUT"} {
			endpoint, body := "/api/sources", []byte(nil)
			if method == "PUT" {
				endpoint, body = path, []byte(`{"name":"forbidden","enabled":false}`)
			}
			for _, auth := range []string{"", "invalid", "synthetic-owner-nonadmin"} {
				status, _, _ := request(method, endpoint, auth, body)
				want := 401
				if auth == "synthetic-owner-nonadmin" {
					want = 403
				}
				if status != want {
					t.Errorf("admin boundary %s status=%d", method, status)
				}
			}
		}
		if calls.Load() != 0 {
			t.Error("unauthorized network request")
		}
		exec(`DELETE FROM remote_sources;DELETE FROM libraries`)
		status, value, _ = request("GET", "/api/sources", admin, nil)
		if status != 200 || !reflect.DeepEqual(value, []any{}) {
			t.Error("empty list contract")
		}
	})
	t.Run("atomic-write-rollback", func(t *testing.T) {
		seed()
		before := state()
		status, _, _ := request("PUT", path, admin, []byte(`{"name":"reject-write","enabled":false,"password":"synthetic-new-🔒"}`))
		if status != 409 || !reflect.DeepEqual(state(), before) {
			t.Error("library failure must roll back source credential and generation")
		}
	})
	for _, change := range []string{"queued", "running", "generation", "credential", "name"} {
		t.Run("late-"+change, func(t *testing.T) {
			seed()
			hook.Store(func(*http.Request) {
				switch change {
				case "queued", "running":
					exec(`INSERT INTO scan_jobs VALUES('late',$1,$2)`, fixture.Library, change)
				case "generation":
					exec(`UPDATE remote_sources SET generation=generation+1`)
				case "credential":
					exec(`UPDATE remote_sources SET credential='changed'`)
				case "name":
					exec(`UPDATE libraries SET name='concurrent'`)
				}
			})
			status, _, _ := request("PUT", path, admin, []byte(`{"name":"stale","enabled":true,"password":"synthetic-new-🔒"}`))
			if status != 409 {
				t.Errorf("stale write status=%d", status)
			}
			var name string
			pool.QueryRow(ctx, `SELECT name FROM libraries`).Scan(&name)
			if name == "stale" {
				t.Error("stale overwrite")
			}
		})
	}
	t.Run("concurrent-enabled-updates", func(t *testing.T) {
		seed()
		checkIdle.Store(false) // Other requests may be in their initial DB read.
		defer checkIdle.Store(true)
		arrived := make(chan struct{}, 2)
		release := make(chan struct{})
		hook.Store(func(r *http.Request) {
			arrived <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
			}
		})
		statuses := make(chan int, 2)
		for i := 0; i < 2; i++ {
			go func() {
				status, _, _ := request("PUT", path, admin, []byte(`{"name":"winner","enabled":true}`))
				statuses <- status
			}()
		}
		for i := 0; i < 2; i++ {
			select {
			case <-arrived:
			case <-time.After(3 * time.Second):
				close(release)
				t.Fatal("both probes did not arrive")
			}
		}
		if pool.Stat().AcquiredConns() != 0 {
			t.Error("DB connection held while both probes wait")
		}
		close(release)
		a, b := <-statuses, <-statuses
		if !((a == 200 && b == 409) || (a == 409 && b == 200)) {
			t.Errorf("concurrent statuses=%d,%d", a, b)
		}
		var generation int
		pool.QueryRow(ctx, `SELECT generation FROM remote_sources`).Scan(&generation)
		if generation != 4 {
			t.Error("generation must advance once")
		}
	})
	t.Run("runtime-cancellation-no-write", func(t *testing.T) {
		seed()
		before := state()
		arrived := make(chan struct{})
		hook.Store(func(r *http.Request) { close(arrived); <-r.Context().Done() })
		result := make(chan int, 1)
		go func() {
			status, _, _ := request("PUT", path, admin, []byte(`{"name":"cancelled","enabled":true}`))
			result <- status
		}()
		select {
		case <-arrived:
		case <-time.After(3 * time.Second):
			t.Fatal("probe did not arrive")
		}
		s.remote.close()
		select {
		case status := <-result:
			if status != 503 {
				t.Errorf("cancel status=%d", status)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("cancel did not settle")
		}
		if !reflect.DeepEqual(before, state()) {
			t.Error("cancelled write persisted")
		}
	})
	if fallback.Load() != 0 {
		t.Errorf("Go path used Python fallback %d times", fallback.Load())
	}
}
