package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

//go:embed trusted_access_fixture.json
var trustedAccessFixture []byte

func TestTrustedAccessActualPython(t *testing.T) {
	var f struct {
		Settings trustedAccessSettings
		Cases    []struct {
			Name, Peer, Method, Mode string
			Headers                  map[string]string
			Identity                 map[string]any
			Status                   int
		}
	}
	if e := tracksDecode(trustedAccessFixture, &f); e != nil {
		t.Fatal(e)
	}
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			a, e := newTrustedAccess(f.Settings)
			if e != nil {
				t.Fatal(e)
			}
			a.run = func(_ context.Context, args ...string) (map[string]any, error) {
				if !reflect.DeepEqual(args, []string{"whois", "--json", c.Headers["X-Forwarded-For"]}) {
					t.Error("unexpected command", args)
				}
				return c.Identity, nil
			}
			r := httptest.NewRequest(c.Method, "http://127.0.0.1:8780/api/status", nil)
			r.RemoteAddr = net.JoinHostPort(c.Peer, "10000")
			for k, v := range c.Headers {
				if k == "Host" {
					r.Host = v
				} else {
					r.Header.Set(k, v)
				}
			}
			mode, e := a.mode(r)
			if c.Status != 0 {
				if coreStatus(e) != c.Status {
					t.Fatal(mode, e)
				}
			} else if e != nil || mode != c.Mode {
				t.Fatal("Python decision differs", mode, e, c.Mode)
			}
		})
	}
}
func TestTrustedAccessSelfAndCache(t *testing.T) {
	a, e := newTrustedAccess(trustedAccessSettings{TailscaleUsers: []string{"42"}})
	if e != nil {
		t.Fatal(e)
	}
	var calls atomic.Int32
	state := "Running"
	a.run = func(_ context.Context, args ...string) (map[string]any, error) {
		calls.Add(1)
		if args[0] == "whois" {
			return nil, errors.New("synthetic self not found")
		}
		return map[string]any{"BackendState": state, "Self": map[string]any{"ID": "n-self", "UserID": json.Number("42"), "TailscaleIPs": []any{"100.90.80.70"}}}, nil
	}
	if !a.authorizedNode(context.Background(), "100.90.80.70") || !a.authorizedNode(context.Background(), "100.90.80.70") || calls.Load() != 2 {
		t.Fatal("self verification/cache failed", calls.Load())
	}
	if a.authorizedNode(context.Background(), "100.90.80.71") {
		t.Fatal("wrong self IP trusted")
	}
	a.mu.Lock()
	a.cache = map[string]trustedIdentity{}
	a.order = nil
	a.mu.Unlock()
	state = "Stopped"
	if a.authorizedNode(context.Background(), "100.90.80.70") {
		t.Fatal("stopped Tailscale granted access")
	}
}
func TestTrustedAccessPostgresHTTP(t *testing.T) {
	ctx, s, _ := sourcePlaylistPostgresFixture(t)
	s.lifecycle = &standaloneLifecycle{}
	access, e := newTrustedAccess(trustedAccessSettings{LocalOrigins: []string{"http://127.0.0.1:8780"}})
	if e != nil {
		t.Fatal(e)
	}
	s.trusted = access
	request := func(method, path, auth string, extra map[string]string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:8780"+path, strings.NewReader(`{}`))
		r.RemoteAddr = "127.0.0.1:10000"
		r.Header.Set("Authorization", auth)
		for k, v := range extra {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var out map[string]any
		if e := tracksDecode(w.Body.Bytes(), &out); e != nil {
			t.Fatal(e)
		}
		if r.Header.Get("Authorization") != auth || w.Header().Get("Set-Cookie") != "" || strings.Contains(w.Body.String(), "synthetic-source-playlist-admin-token") {
			t.Fatal("trusted request changed original credential or exposed secret")
		}
		return w.Code, out
	}
	code, out := request(http.MethodGet, "/api/status", "", nil)
	if code != 200 || out["auth_mode"] != "local" || out["admin"] != true {
		t.Fatal(code, out)
	}
	code, out = request(http.MethodGet, "/api/status", "Bearer "+sourcePlaylistTestReader, nil)
	if code != 200 || out["auth_mode"] != "token" || out["admin"] != false || out["user_id"] != "synthetic-reader" {
		t.Fatal("scoped token promoted", code, out)
	}
	code, _ = request(http.MethodGet, "/api/status", "Bearer invalid", nil)
	if code != 401 {
		t.Fatal(code)
	}
	code, _ = request(http.MethodGet, "/api/status", "", map[string]string{"Origin": "https://evil.invalid"})
	if code != 403 {
		t.Fatal(code)
	}
	code, _ = request(http.MethodPost, "/api/catalog/query", "", nil)
	if code != 403 {
		t.Fatal(code)
	}
	code, _ = request(http.MethodPost, "/api/catalog/query", "", map[string]string{"X-Music-Core-Request": "controller"})
	if code != 200 {
		t.Fatal(code)
	}
	code, _ = request(http.MethodGet, "/api/status", "", map[string]string{"X-Forwarded-For": "127.0.0.1"})
	if code != 401 {
		t.Fatal(code)
	}
	// The automatic owner still sees the current catalog, not cached grants.
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_assets`)
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM file_assets`)
	code, out = request(http.MethodGet, "/api/status", "", nil)
	if code != 200 || artistString(out["file_count"]) != "0" {
		t.Fatal(code, out)
	}
}
func TestTrustedAccessConfigurationAndCommand(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "trust.json")
	if e := os.WriteFile(path, []byte(`{"local_origins":["http://127.0.0.1:8780"],"tailscale_user_ids":["42"]}`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := loadTrustedAccess(path); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte(`{"local_origins":[null]}`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := loadTrustedAccess(path); e == nil {
		t.Fatal("invalid config accepted")
	}
	if e := os.WriteFile(path, []byte(strings.Repeat(" ", 64*1024+1)), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := loadTrustedAccess(path); e == nil {
		t.Fatal("unbounded config accepted")
	}
	script := filepath.Join(dir, "synthetic-cli")
	if e := os.WriteFile(script, []byte("#!/bin/sh\ncase \"$1\" in\nwhois) printf '%s' '{\"Node\":{\"ID\":7},\"UserProfile\":{\"ID\":42}}';;\nstatus) sleep 10;;\nesac\n"), 0700); e != nil {
		t.Fatal(e)
	}
	a, e := newTrustedAccess(trustedAccessSettings{CLI: script})
	if e != nil {
		t.Fatal(e)
	}
	value, e := a.command(context.Background(), "whois", "--json", "100.90.80.70")
	if e != nil || artistString(artistMap(value["Node"])["ID"]) != "7" {
		t.Fatal(value, e)
	}
	if _, e = a.command(context.Background(), "serve", "--json"); e == nil {
		t.Fatal("mutation command allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, e = a.command(ctx, "status", "--json"); e == nil || time.Since(start) > time.Second {
		t.Fatal("canceled CLI was not bounded", e)
	}
}

func TestTrustedAccessDuplicateHeadersAndCacheBound(t *testing.T) {
	a, e := newTrustedAccess(trustedAccessSettings{LocalOrigins: []string{"http://127.0.0.1:8780"}, TailscaleUsers: []string{"42"}})
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8780/api/status", nil)
	r.RemoteAddr = "127.0.0.1:10000"
	r.Header.Add("Origin", "http://127.0.0.1:8780")
	r.Header.Add("Origin", "https://evil.invalid")
	if _, e = a.mode(r); coreStatus(e) != 403 {
		t.Fatal("duplicate Origin accepted", e)
	}
	a.run = func(_ context.Context, args ...string) (map[string]any, error) {
		return map[string]any{"Node": map[string]any{"ID": json.Number("7"), "User": json.Number("42"), "Addresses": []any{args[2] + "/32"}}, "UserProfile": map[string]any{"ID": json.Number("42")}}, nil
	}
	for i := 0; i < 260; i++ {
		address := fmt.Sprintf("100.64.%d.%d", i/256, i%256)
		if !a.authorizedNode(context.Background(), address) {
			t.Fatal(address)
		}
	}
	if len(a.cache) != 256 || len(a.order) != 256 {
		t.Fatal("identity cache exceeded bound")
	}
	if _, ok := a.cache["100.64.0.0"]; ok {
		t.Fatal("old entry not evicted")
	}
	// The legacy backend must never receive a synthesized owner credential.
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("owner sent to legacy proxy")
		}
		w.WriteHeader(401)
	}))
	defer backend.Close()
	upstream, _ := url.Parse(backend.URL)
	s := newServer(nil, "synthetic-standalone-test-admin-token", upstream)
	s.trusted = a
	r = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8780/api/unknown", nil)
	r.RemoteAddr = "127.0.0.1:10000"
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
}
