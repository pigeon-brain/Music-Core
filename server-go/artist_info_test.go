package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type artistInfoTransport func(*http.Request) (*http.Response, error)

func (f artistInfoTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func artistInfoTestClient(m *artistMetadataRuntime, provider *httptest.Server) {
	endpoint, _ := url.Parse(provider.URL)
	m.client.Transport = artistInfoTransport(func(r *http.Request) (*http.Response, error) {
		next := r.Clone(r.Context())
		u := *r.URL
		u.Scheme, u.Host = endpoint.Scheme, endpoint.Host
		next.URL = &u
		next.Host = r.URL.Host
		return http.DefaultTransport.RoundTrip(next)
	})
}
func TestArtistInfoActualPython(t *testing.T) {
	var f struct {
		InfoCases []struct {
			Name, ID  string
			Value     map[string]any
			Responses map[string]any
			Expected  json.RawMessage
			Status    int
		} `json:"info_cases"`
		Search struct {
			Query    string
			Value    any
			Expected json.RawMessage
		}
	}
	if e := tracksDecode(artistEditsFixture, &f); e != nil {
		t.Fatal(e)
	}
	for _, c := range f.InfoCases {
		t.Run(c.Name, func(t *testing.T) {
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					t.Error("credential forwarded to public API")
				}
				value := c.Responses[r.Host]
				if r.Host == "musicbrainz.org" {
					value = c.Value
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(value)
			}))
			defer provider.Close()
			m := newArtistMetadataRuntime()
			artistInfoTestClient(m, provider)
			out, e := m.fetchInfo(context.Background(), c.ID)
			if c.Status != 0 {
				if e == nil {
					t.Fatal("invalid public identity accepted")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			stateImportTestEqual(t, out, c.Expected)
		})
	}
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("query") != `artist:"A \+ B \/ 合成"` {
			t.Errorf("search literal differs: %s", r.URL.Query().Get("query"))
		}
		_ = json.NewEncoder(w).Encode(f.Search.Value)
	}))
	defer provider.Close()
	m := newArtistMetadataRuntime()
	artistInfoTestClient(m, provider)
	out, e := m.search(context.Background(), f.Search.Query)
	if e != nil {
		t.Fatal(e)
	}
	stateImportTestEqual(t, out, f.Search.Expected)
	out[0].(map[string]any)["name"] = "mutation"
	replay, e := m.search(context.Background(), f.Search.Query)
	if e != nil {
		t.Fatal(e)
	}
	stateImportTestEqual(t, replay, f.Search.Expected)
	if calls.Load() != 1 {
		t.Fatal("cached search used network")
	}
	if e = m.acquire(); e != nil {
		t.Fatal(e)
	}
	if e = m.acquire(); e != nil {
		t.Fatal(e)
	}
	if coreStatus(m.acquire()) != 429 {
		t.Fatal("unbounded metadata concurrency")
	}
	m.release()
	m.release()
	for _, endpoint := range []string{"http://musicbrainz.org/ws/2/artist", "https://private.invalid/", "https://user:password@musicbrainz.org/"} {
		if _, e = m.read(context.Background(), endpoint, nil, 1024); e == nil {
			t.Fatal("unsafe public endpoint", endpoint)
		}
	}
}

func TestArtistInfoPostgresHTTPAndFences(t *testing.T) {
	ctx, s, _, artist := artistEditFixture(t)
	admin := "Bearer synthetic-source-playlist-admin-token"
	// A blocked public request must not consume even a one-connection DB pool.
	cfg := s.pool.Config().Copy()
	cfg.MaxConns = 1
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(pool.Close)
	s.pool = pool
	var calls atomic.Int32
	var mismatch atomic.Bool
	var block atomic.Bool
	entered, release := make(chan struct{}, 1), make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if block.Load() {
			entered <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		id := r.URL.Path[len("/ws/2/artist/"):]
		if mismatch.Load() {
			id = "00000000-0000-4000-8000-000000000123"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "type": "Person", "country": "KR"})
	}))
	defer provider.Close()
	artistInfoTestClient(s.artistMetadata, provider)
	path := "/api/browse/artists/" + artist + "/info"
	input := map[string]any{"musicbrainz_id": "00000000-0000-4000-8000-000000000120"}
	artistEditHTTP(t, s, http.MethodPost, path, "Bearer "+sourcePlaylistTestReader, input, 403)
	result := artistEditHTTP(t, s, http.MethodPost, path, admin, input, 200)
	if result["musicbrainz_id"] != nil {
		t.Fatal("profile selection rewrote artist identity")
	}
	if artistMap(result["info"])["musicbrainz_id"] != input["musicbrainz_id"] {
		t.Fatal(result)
	}
	artistEditHTTP(t, s, http.MethodPost, path, admin, input, 200)
	artistEditHTTP(t, s, http.MethodGet, "/api/browse/artists/"+artist, admin, nil, 200)
	if calls.Load() != 1 {
		t.Fatal("cached/profile GET used network")
	}
	mismatch.Store(true)
	s.artistMetadata.last = time.Time{}
	input["musicbrainz_id"] = "00000000-0000-4000-8000-000000000121"
	artistEditHTTP(t, s, http.MethodPost, path, admin, input, 502)
	mismatch.Store(false)
	unchanged := artistEditHTTP(t, s, http.MethodGet, "/api/browse/artists/"+artist, admin, nil, 200)
	stateImportTestEqual(t, unchanged, mustArtistJSON(t, result))
	block.Store(true)
	s.artistMetadata.last = time.Time{}
	done := make(chan error, 1)
	go func() {
		_, err := s.artistInfoRequest(ctx, admin, artist, "", "00000000-0000-4000-8000-000000000121", false)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("public read did not start")
	}
	short, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	_, e = s.pool.Exec(short, `UPDATE libraries SET status='unavailable'`)
	cancel()
	if e != nil {
		close(release)
		t.Fatal("DB held during public read", e)
	}
	close(release)
	select {
	case e = <-done:
		if coreStatus(e) != 404 {
			t.Fatal("late unavailable artist accepted", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("public request did not end")
	}
	var raw []byte
	if e = s.pool.QueryRow(ctx, `SELECT "values" FROM artist_profiles WHERE artist_id=$1`, artist).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	var profile map[string]any
	if e = tracksDecode(raw, &profile); e != nil {
		t.Fatal(e)
	}
	if profile["musicbrainz_id"] != "00000000-0000-4000-8000-000000000120" {
		t.Fatal("late failure overwrote profile")
	}
}
func mustArtistJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, e := json.Marshal(value)
	if e != nil {
		t.Fatal(e)
	}
	return raw
}
