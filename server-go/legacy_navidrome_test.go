package main

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

//go:embed legacy_navidrome_fixture.json
var legacyNavFixture []byte

func TestLegacyNavidromePythonContract(t *testing.T) {
	var f struct {
		Cases []struct {
			Name     string
			Snapshot legacyNavSnapshot
			Songs    []map[string]any
			Root     string
			Verify   bool
			Matches  map[string]bool
			Counts   map[string]int
			Mappings []legacyNavMapping
			States   []struct {
				Asset  string
				Values map[string]any
			}
			Calls [][]string
		}
		Paths []struct {
			Raw, Root   string
			Key, Source *string
		}
	}
	if e := tracksDecode(legacyNavFixture, &f); e != nil {
		t.Fatal(e)
	}
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			calls := [][]string{}
			p, e := legacyNavDecide(context.Background(), c.Snapshot, c.Songs, c.Root, c.Verify, func(_ context.Context, id string, a legacyNavAsset) (bool, error) {
				calls = append(calls, []string{id, a.Size, a.Hash})
				v, ok := c.Matches[id]
				return !ok || v, nil
			})
			if e != nil {
				t.Fatal(e)
			}
			mappings := append([]legacyNavMapping{}, c.Snapshot.Mappings...)
			states := []struct {
				Asset  string
				Values map[string]any
			}{}
			for _, v := range p.Changes {
				mappings = append(mappings, v.New...)
				states = append(states, struct {
					Asset  string
					Values map[string]any
				}{v.Asset, v.Values})
			}
			sort.Slice(mappings, func(i, j int) bool { return mappings[i].External < mappings[j].External })
			sort.Slice(states, func(i, j int) bool { return states[i].Asset < states[j].Asset })
			if !reflect.DeepEqual(p.Counts, c.Counts) || !reflect.DeepEqual(mappings, c.Mappings) || !reflect.DeepEqual(calls, c.Calls) {
				t.Fatalf("counts/mappings/calls mismatch: %#v %#v %#v", p.Counts, mappings, calls)
			}
			left, _ := json.Marshal(states)
			right, _ := json.Marshal(c.States)
			var l, r any
			_ = tracksDecode(left, &l)
			_ = tracksDecode(right, &r)
			if !mixRecipeJSONEqual(l, r) {
				t.Fatalf("raw state differs %s / %s", left, right)
			}
		})
	}
	for _, p := range f.Paths {
		expected := ""
		if p.Key != nil {
			expected = *p.Key
		}
		if got := legacyNavPath(p.Raw); got != expected {
			t.Errorf("path %q: %q != %q", p.Raw, got, expected)
		}
		expected = ""
		if p.Source != nil {
			expected = *p.Source
		}
		if got := legacyNavSourcePath(p.Raw, p.Root); got != expected {
			t.Errorf("source %q root %q: %q != %q", p.Raw, p.Root, got, expected)
		}
	}
}

type legacyNavTestProvider struct {
	mu               sync.Mutex
	songs            []map[string]any
	entries          []map[string]any
	calls            []string
	originals        map[string]string
	failPage, repeat bool
	gate             bool
	entered, release chan struct{}
}

func (p *legacyNavTestProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.ParseForm() != nil || r.URL.RawQuery != "" || r.Form.Get("u") != "synthetic-user" || r.Form.Has("p") || r.Form.Has("password") {
		http.Error(w, "invalid synthetic auth boundary", 400)
		return
	}
	expected := md5.Sum([]byte("synthetic-provider-password" + r.Form.Get("s")))
	if r.Form.Get("t") != hex.EncodeToString(expected[:]) {
		http.Error(w, "invalid salted auth", 400)
		return
	}
	method := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/rest/"), ".view")
	p.mu.Lock()
	p.calls = append(p.calls, method)
	songs := append([]map[string]any{}, p.songs...)
	entries := append([]map[string]any{}, p.entries...)
	fail, repeat := p.failPage, p.repeat
	body := p.originals[r.Form.Get("id")]
	gate := p.gate && method == "search3"
	entered, release := p.entered, p.release
	if gate {
		p.gate = false
	}
	p.mu.Unlock()
	if gate {
		close(entered)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
	}
	root := map[string]any{"status": "ok", "version": "1.16.1", "serverVersion": "synthetic-1"}
	switch method {
	case "ping":
	case "search3":
		if r.Form.Get("songOffset") != "0" {
			if fail {
				http.Error(w, "synthetic page failure", 502)
				return
			}
			if !repeat {
				songs = []map[string]any{}
			}
		}
		root["searchResult3"] = map[string]any{"song": songs}
	case "getPlaylists":
		root["playlists"] = map[string]any{"playlist": []any{map[string]any{"id": "list", "name": "합성 🎵", "songCount": len(entries)}}}
	case "getPlaylist":
		root["playlist"] = map[string]any{"id": "list", "name": "합성 🎵", "entry": entries}
	case "download":
		if r.Form.Get("format") != "raw" || r.Header.Get("Accept-Encoding") != "identity" {
			http.Error(w, "raw evidence required", 400)
			return
		}
		w.Header().Set("Content-Type", "audio/flac")
		_, _ = w.Write([]byte(body))
		return
	default:
		http.Error(w, "upstream writes forbidden", 405)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"subsonic-response": root})
}
func legacyNavPostgresFixture(t *testing.T) (context.Context, *server, *legacyNavTestProvider) {
	t.Helper()
	ctx, s, _ := sourcePlaylistPostgresFixture(t)
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_assets`)
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_sources`)
	body := "original"
	hash := sha256.Sum256([]byte(body))
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET relative_path='Album/a.flac',size='8',content_hash=$1`, hex.EncodeToString(hash[:]))
	p := &legacyNavTestProvider{songs: []map[string]any{{"id": "one", "path": "Album/a.flac", "starred": true, "userRating": json.Number("2.5"), "playCount": json.Number("9007199254740993")}}, entries: []map[string]any{{"id": "one"}, {"id": "one"}}, originals: map[string]string{"one": body, "two": body}}
	upstream := httptest.NewServer(p)
	t.Cleanup(upstream.Close)
	s.lifecycle = &standaloneLifecycle{config: standaloneSettings{navidromeURL: upstream.URL, navidromeUser: "synthetic-user", navidromePassword: "synthetic-provider-password", navidromeMusicRoot: "/music"}}
	return ctx, s, p
}
func legacyNavCount(t *testing.T, ctx context.Context, s *server, table string) int {
	t.Helper()
	var n int
	if e := s.pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); e != nil {
		t.Fatal(e)
	}
	return n
}
func TestLegacyNavidromePostgresHTTP(t *testing.T) {
	ctx, s, p := legacyNavPostgresFixture(t)
	const prefix = "/api/providers/navidrome/"
	admin := artistResolveAdmin
	artistEditHTTP(t, s, "POST", prefix+"probe", "Bearer "+sourcePlaylistTestReader, nil, 403)
	probe := artistEditHTTP(t, s, "POST", prefix+"probe", admin, nil, 200)
	if probe["writes_performed"] != false || probe["connected"] != true {
		t.Fatal(probe)
	}
	req := httptest.NewRequest("GET", prefix+"playlists", nil)
	req.Header.Set("Authorization", admin)
	out := httptest.NewRecorder()
	s.ServeHTTP(out, req)
	if out.Code != 200 || !strings.Contains(out.Body.String(), `"owner":"navidrome"`) {
		t.Fatal(out.Code, out.Body.String())
	}
	artistEditHTTP(t, s, "POST", prefix+"sync", admin, map[string]any{"library_id": 3, "verify_duplicate_paths": true}, 422)
	artistEditHTTP(t, s, "POST", prefix+"sync", admin, map[string]any{"library_id": "absent"}, 404)
	result := artistEditHTTP(t, s, "POST", prefix+"sync", admin, map[string]any{"library_id": sourcePlaylistTestLibrary}, 200)
	if artistPositive(result["mapped"]) != 1 || artistPositive(result["states_updated"]) != 1 {
		t.Fatal(result)
	}
	var values []byte
	if e := s.pool.QueryRow(ctx, `SELECT "values" FROM provider_user_state`).Scan(&values); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(values), "9007199254740993") || !strings.Contains(string(values), "2.5") {
		t.Fatal("raw state lost", string(values))
	}
	provenance := artistEditHTTP(t, s, "GET", "/api/assets/"+sourcePlaylistTestAsset+"/provenance", admin, nil, 200)
	if provenance["navidrome_user_state"] == nil {
		t.Fatal(provenance)
	}
	guest := artistEditHTTP(t, s, "GET", "/api/assets/"+sourcePlaylistTestAsset+"/provenance", "Bearer "+sourcePlaylistTestReader, nil, 200)
	if guest["navidrome_user_state"] != nil {
		t.Fatal("state leaked to another user")
	}
	playlist := artistEditHTTP(t, s, "POST", prefix+"playlists/list/copy", admin, nil, 201)
	entries := artistArray(playlist["entries"])
	if len(entries) != 2 || entries[0] != sourcePlaylistTestAsset || entries[1] != entries[0] || playlist["name"] != "합성 🎵 · 가져온 사본" || playlist["owner"] != "core" {
		t.Fatal(playlist)
	}
	// This copy is local and survives a new Go server using the same database.
	second := newServer(s.pool, "synthetic-source-playlist-admin-token", nil)
	restored := artistEditHTTP(t, second, "GET", "/api/playlists/"+artistString(playlist["id"]), admin, nil, 200)
	if !reflect.DeepEqual(restored["entries"], playlist["entries"]) {
		t.Fatal(restored)
	}
	p.mu.Lock()
	p.entries = []map[string]any{{"id": "unlinked"}}
	p.mu.Unlock()
	artistEditHTTP(t, s, "POST", prefix+"playlists/list/copy", admin, nil, 409)
	if legacyNavCount(t, ctx, s, "playlists") != 1 {
		t.Fatal("partial unmatched playlist saved")
	}
	p.mu.Lock()
	calls := append([]string{}, p.calls...)
	p.mu.Unlock()
	for _, m := range calls {
		if !slices.Contains([]string{"ping", "search3", "getPlaylists", "getPlaylist", "download"}, m) {
			t.Fatal("upstream write", m)
		}
	}
	if legacyNavCount(t, ctx, s, "user_tags") != 0 || legacyNavCount(t, ctx, s, "listen_events") != 0 {
		t.Fatal("legacy import changed native user state")
	}
}
func TestLegacyNavidromeAtomicAndLateFences(t *testing.T) {
	for _, mode := range []string{"failed page", "repeated page", "changed file", "changed mapping", "DB rollback"} {
		t.Run(mode, func(t *testing.T) {
			ctx, s, p := legacyNavPostgresFixture(t)
			switch mode {
			case "failed page":
				p.failPage = true
			case "repeated page":
				p.repeat = true
			case "DB rollback":
				scanJobsSQL(t, ctx, s.pool, `CREATE FUNCTION reject_legacy_state() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic state failure'; END $$`)
				scanJobsSQL(t, ctx, s.pool, `CREATE TRIGGER reject_legacy_state BEFORE INSERT ON provider_user_state FOR EACH ROW EXECUTE FUNCTION reject_legacy_state()`)
			default:
				p.mu.Lock()
				p.entered, p.release = make(chan struct{}), make(chan struct{})
				p.gate = true
				entered, release := p.entered, p.release
				p.mu.Unlock()
				var once sync.Once
				unblock := func() { once.Do(func() { close(release) }) }
				defer unblock()
				done := make(chan error, 1)
				go func() { _, e := s.legacyNavSync(ctx, artistResolveAdmin, sourcePlaylistTestLibrary, false); done <- e }()
				select {
				case <-entered:
				case <-time.After(2 * time.Second):
					t.Fatal("provider did not start")
				}
				limited, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
				query := `UPDATE file_assets SET content_hash='changed'`
				if mode == "changed mapping" {
					query = fmt.Sprintf(`INSERT INTO provider_mappings(id,instance,external_id,asset_id,method) VALUES('synthetic-manual','%s','one','%s','manual')`, discoveryInstance, sourcePlaylistTestAsset)
				}
				_, e := s.pool.Exec(limited, query)
				cancel()
				if e != nil {
					t.Fatal("external read held the single database connection", e)
				}
				unblock()
				e = <-done
				code, ok := e.(*coreHTTPError)
				if !ok || code.Status != 409 {
					t.Fatal("late snapshot mutation accepted", e)
				}
				if legacyNavCount(t, ctx, s, "provider_user_state") != 0 {
					t.Fatal("late stale state persisted")
				}
				return
			}
			if _, e := s.legacyNavSync(ctx, artistResolveAdmin, sourcePlaylistTestLibrary, false); e == nil {
				t.Fatal("failed snapshot was accepted")
			}
			if legacyNavCount(t, ctx, s, "provider_mappings") != 0 || legacyNavCount(t, ctx, s, "provider_user_state") != 0 {
				t.Fatal("partial import persisted")
			}
		})
	}
}
func TestLegacyNavidromeOriginalAliases(t *testing.T) {
	for _, mode := range []string{"verified", "mismatch", "conflict"} {
		t.Run(mode, func(t *testing.T) {
			ctx, s, p := legacyNavPostgresFixture(t)
			song := map[string]any{"id": "two", "path": "/music/Album/a.flac", "starred": true, "userRating": json.Number("2.5"), "playCount": json.Number("9007199254740993")}
			p.songs = append(p.songs, song)
			if mode == "mismatch" {
				p.originals["two"] = "wrong123"
			}
			if mode == "conflict" {
				song["userRating"] = json.Number("5")
			}
			value, e := s.legacyNavSync(ctx, artistResolveAdmin, sourcePlaylistTestLibrary, true)
			if e != nil {
				t.Fatal(e)
			}
			counts := value.(map[string]int)
			if mode == "verified" {
				if counts["mapped"] != 2 || counts["verified_aliases"] != 2 || legacyNavCount(t, ctx, s, "provider_user_state") != 1 {
					t.Fatal(counts)
				}
				var method string
				if e = s.pool.QueryRow(ctx, `SELECT method FROM provider_mappings LIMIT 1`).Scan(&method); e != nil || method != "verified_original_alias" {
					t.Fatal(method, e)
				}
			} else {
				key := "content_mismatches"
				if mode == "conflict" {
					key = "state_conflicts"
				}
				if counts[key] != 2 || counts["ambiguous"] != 2 || legacyNavCount(t, ctx, s, "provider_mappings") != 0 {
					t.Fatal(counts)
				}
			}
		})
	}
}

func TestLegacyNavidromeOriginalHTTPBoundaries(t *testing.T) {
	for _, mode := range []string{"valid", "XML", "JSON", "short", "long", "wrong hash", "redirect", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			runtime := newRemoteSourcesRuntime()
			defer runtime.close()
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = r.ParseForm()
				if r.Method != "POST" || r.URL.RawQuery != "" || r.Form.Get("format") != "raw" || r.Header.Get("Accept-Encoding") != "identity" {
					t.Error("original credential/raw boundary")
				}
				if mode == "redirect" {
					w.Header().Set("Location", "http://must-not-contact.invalid/secret")
					w.WriteHeader(302)
					return
				}
				if mode == "cancelled" {
					<-r.Context().Done()
					return
				}
				w.Header().Set("Content-Type", "audio/flac")
				if mode == "XML" {
					w.Header().Set("Content-Type", "application/xml")
				}
				if mode == "JSON" {
					w.Header().Set("Content-Type", "application/json")
				}
				w.WriteHeader(200)
				w.(http.Flusher).Flush() // Chunked: compare actual bytes, not only Content-Length.
				body := "original"
				if mode == "short" {
					body = "orig"
				}
				if mode == "long" {
					body += "x"
				}
				if mode == "wrong hash" {
					body = "wrong123"
				}
				_, _ = io.WriteString(w, body)
			}))
			defer provider.Close()
			ctx := context.Background()
			if mode == "cancelled" {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, 40*time.Millisecond)
				defer stop()
			}
			sum := sha256.Sum256([]byte("original"))
			s := &server{remote: runtime}
			c := standaloneSettings{navidromeURL: provider.URL, navidromeUser: "synthetic-user", navidromePassword: "synthetic-provider-password"}
			ok, e := s.legacyNavOriginal(ctx, c, "one", legacyNavAsset{Size: "8", Hash: hex.EncodeToString(sum[:])})
			if mode == "valid" {
				if !ok || e != nil {
					t.Fatal(ok, e)
				}
			} else if mode == "redirect" || mode == "cancelled" {
				if e == nil || strings.Contains(e.Error(), provider.URL) || strings.Contains(e.Error(), "secret") {
					t.Fatal("failed HTTP evidence or private URL leaked", e)
				}
			} else if ok || e != nil {
				t.Fatal("invalid byte evidence accepted", mode, ok, e)
			}
		})
	}
}
