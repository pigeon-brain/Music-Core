package main

import (
	"context"
	"crypto/md5"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

//go:embed discovery_provider_fixture.json
var discoveryProviderFixture []byte

func TestDiscoveryProviderPythonWire(t *testing.T) {
	var fixture struct {
		Cases []struct {
			Name     string
			Roots    []map[string]any
			Limit    int
			Expected []sonicCandidate
			Invalid  bool
			Calls    []map[string]any
		}
	}
	if err := tracksDecode(discoveryProviderFixture, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, item := range fixture.Cases {
		t.Run(item.Name, func(t *testing.T) {
			calls := []map[string]any{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Error(err)
				}
				if r.Method != "POST" || r.URL.RawQuery != "" || r.Form.Get("u") != "fixture-user" || r.Form.Get("v") != "1.16.1" || r.Form.Get("c") != "MusicCore" || r.Form.Get("f") != "json" {
					t.Error("wire parameters differ")
				}
				salt := r.Form.Get("s")
				sum := md5.Sum([]byte("fixture-password" + salt))
				if len(salt) != 24 || r.Form.Get("t") != hex.EncodeToString(sum[:]) || r.Form.Get("p") != "" {
					t.Error("salted authentication differs")
				}
				call := map[string]any{"method": strings.TrimPrefix(r.URL.Path, "/rest/"), "id": nil, "count": nil}
				for _, key := range []string{"id", "count"} {
					if values, ok := r.Form[key]; ok {
						call[key] = values
					}
				}
				calls = append(calls, call)
				at := len(calls) - 1
				if at >= len(item.Roots) {
					at = len(item.Roots) - 1
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"subsonic-response": item.Roots[at]})
			}))
			defer server.Close()
			provider, err := newDiscoverySonicProvider(server.URL, "fixture-user", "fixture-password")
			if err != nil {
				t.Fatal(err)
			}
			defer provider.close()
			result, err := provider.sonicCandidates(context.Background(), "fixture-song", item.Limit)
			if item.Invalid {
				if err == nil {
					t.Fatal("invalid response accepted")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				qualityEqual(t, result, item.Expected)
			}
			qualityEqual(t, calls, item.Calls)
		})
	}
}

func TestDiscoveryProviderBoundaries(t *testing.T) {
	for _, base := range []string{"", "file:///tmp/a", "http://user:pass@host", "https://host?q=private", "https://host#fragment"} {
		if _, err := newDiscoverySonicProvider(base, "u", "p"); err == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
	extension := `{"subsonic-response":{"status":"ok","openSubsonicExtensions":[{"name":"sonicSimilarity","versions":[1]}]}}`
	for _, kind := range []string{"oversize", "cancel", "invalid-json", "redirect", "failed", "cached-extension"} {
		t.Run(kind, func(t *testing.T) {
			var extensions, redirected atomic.Int64
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1); w.WriteHeader(200) }))
			defer other.Close()
			ended := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "Extensions") {
					extensions.Add(1)
					_, _ = io.WriteString(w, extension)
					return
				}
				switch kind {
				case "oversize":
					_, _ = io.Copy(w, io.LimitReader(strings.NewReader(strings.Repeat("x", (8<<20)+1)), (8<<20)+1))
				case "cancel":
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					ended <- struct{}{}
				case "invalid-json":
					_, _ = io.WriteString(w, `{"subsonic-response":null}`)
				case "redirect":
					http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
				case "failed":
					w.WriteHeader(500)
					_, _ = io.WriteString(w, "private-detail")
				default:
					_, _ = io.WriteString(w, `{"subsonic-response":{"status":"ok","sonicMatch":[]}}`)
				}
			}))
			defer server.Close()
			provider, err := newDiscoverySonicProvider(server.URL, "private-user", "private-password")
			if err != nil {
				t.Fatal(err)
			}
			defer provider.close()
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			_, err = provider.sonicCandidates(ctx, "fixture", 1000)
			if kind == "cached-extension" {
				if err != nil {
					t.Fatal(err)
				}
				_, err = provider.sonicCandidates(context.Background(), "fixture", 1000)
				if err != nil || extensions.Load() != 1 {
					t.Fatal("extension check was not reused")
				}
				return
			}
			if err == nil {
				t.Fatal("invalid response accepted")
			}
			if strings.Contains(err.Error(), server.URL) || strings.Contains(err.Error(), "private") {
				t.Fatal("private error leaked")
			}
			if redirected.Load() != 0 {
				t.Fatal("redirect forwarded credentials")
			}
			if kind == "cancel" {
				select {
				case <-ended:
				case <-time.After(time.Second):
					t.Fatal("cancel left upstream request running")
				}
			}
		})
	}
}
