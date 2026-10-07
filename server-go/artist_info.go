package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type artistSearchEntry struct {
	at   time.Time
	rows []any
}
type artistMetadataRuntime struct {
	client   *http.Client
	slots    chan struct{}
	mb       sync.Mutex
	last     time.Time
	cacheMu  sync.Mutex
	cache    map[string]artistSearchEntry
	order    []string
	previews artistPreviewCache
}

func newArtistMetadataRuntime() *artistMetadataRuntime {
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext, TLSHandshakeTimeout: 3 * time.Second, MaxConnsPerHost: 2, MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second}
	return &artistMetadataRuntime{client: &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, slots: make(chan struct{}, 2), cache: map[string]artistSearchEntry{}}
}
func (m *artistMetadataRuntime) acquire() error {
	select {
	case m.slots <- struct{}{}:
		return nil
	default:
		return &coreHTTPError{429, "정보 조회 중입니다. 잠시 후 다시 시도하세요."}
	}
}
func (m *artistMetadataRuntime) release() { <-m.slots }

var artistWikipediaHost = regexp.MustCompile(`^[a-z-]+\.wikipedia\.org$`)
var artistWikidataID = regexp.MustCompile(`^Q[0-9]+$`)

// The API host is selected by the implementation, never by an input URL.
func (m *artistMetadataRuntime) read(ctx context.Context, endpoint string, params url.Values, limit int64) (map[string]any, error) {
	u, e := url.Parse(endpoint)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return nil, errors.New("invalid artist API endpoint")
	}
	host := u.Hostname()
	if host != "musicbrainz.org" && host != "www.wikidata.org" && !artistWikipediaHost.MatchString(host) {
		return nil, errors.New("invalid artist API host")
	}
	u.RawQuery = params.Encode()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("User-Agent", "MusicCore/0.3.107 (artist metadata; https://musicbrainz.org/doc/MusicBrainz_API)")
	req.Header.Set("Accept", "application/json")
	response, e := m.client.Do(req)
	if e != nil {
		return nil, e
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return nil, errors.New("artist API request failed")
	}
	raw, e := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if e != nil {
		return nil, e
	}
	if int64(len(raw)) > limit || !documentJSONUnicode(raw) {
		return nil, errors.New("invalid artist API response")
	}
	var value map[string]any
	if e = tracksDecode(raw, &value); e != nil || value == nil {
		return nil, errors.New("invalid artist API object")
	}
	return value, nil
}
func (m *artistMetadataRuntime) musicbrainz(ctx context.Context, path string, params url.Values, limit int64) (map[string]any, error) {
	m.mb.Lock()
	defer m.mb.Unlock()
	if delay := time.Until(m.last.Add(1100 * time.Millisecond)); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	m.last = time.Now()
	return m.read(ctx, "https://musicbrainz.org/ws/2/"+path, params, limit)
}
func artistLiteralQuery(field, value string) string {
	var out strings.Builder
	out.WriteString(field + `:"`)
	for _, r := range value {
		if strings.ContainsRune(`+-!(){}[]^"~*?:\/|&`, r) {
			out.WriteByte('\\')
		}
		out.WriteRune(r)
	}
	out.WriteByte('"')
	return out.String()
}
func artistString(v any) string {
	if v == nil {
		return ""
	}
	s, _ := discoveryRuleString(v, false)
	return s
}
func artistShort(v any, max int) string {
	r := []rune(artistString(v))
	if len(r) > max {
		r = r[:max]
	}
	return string(r)
}
func artistMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}
func artistArray(v any) []any { a, _ := v.([]any); return a }
func (m *artistMetadataRuntime) search(ctx context.Context, query string) ([]any, error) {
	m.cacheMu.Lock()
	cached, ok := m.cache[query]
	if ok && time.Since(cached.at) < 15*time.Minute {
		m.touch(query)
		m.cacheMu.Unlock()
		return scanArtistCopy(cached.rows).([]any), nil
	}
	m.cacheMu.Unlock()
	if e := m.acquire(); e != nil {
		return nil, e
	}
	defer m.release()
	value, e := m.musicbrainz(ctx, "artist", url.Values{"fmt": {"json"}, "query": {artistLiteralQuery("artist", query)}, "limit": {"20"}}, 256*1024)
	if e != nil {
		return nil, &coreHTTPError{502, "아티스트 검색 서비스에 연결하지 못했습니다."}
	}
	raw := value["artists"]
	if raw == nil {
		raw = []any{}
	}
	rows, ok := raw.([]any)
	if !ok {
		return nil, &coreHTTPError{502, "아티스트 검색 서비스에 연결하지 못했습니다."}
	}
	candidates := []any{}
	seen := map[string]bool{}
	for n, v := range rows {
		if n >= 20 {
			break
		}
		r, ok := v.(map[string]any)
		if !ok {
			continue
		}
		id, e := tracksUUID(documentStrip(artistString(r["id"])))
		name, ok := r["name"].(string)
		if e != nil || !ok || documentStrip(name) == "" || seen[id] {
			continue
		}
		seen[id] = true
		candidates = append(candidates, map[string]any{"id": id, "name": artistShort(name, 500), "disambiguation": artistShort(r["disambiguation"], 1000), "type": artistShort(r["type"], 100), "country": artistShort(r["country"], 100)})
	}
	m.cacheMu.Lock()
	m.cache[query] = artistSearchEntry{time.Now(), scanArtistCopy(candidates).([]any)}
	m.touch(query)
	for len(m.order) > 64 {
		delete(m.cache, m.order[0])
		m.order = m.order[1:]
	}
	m.cacheMu.Unlock()
	return candidates, nil
}
func (m *artistMetadataRuntime) touch(query string) {
	for i, q := range m.order {
		if q == query {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
	m.order = append(m.order, query)
}
func artistSafeLink(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && utf8.RuneCountInString(raw) <= 2000
}
func (m *artistMetadataRuntime) fetchInfo(ctx context.Context, id string) (map[string]any, error) {
	value, e := m.musicbrainz(ctx, "artist/"+id, url.Values{"fmt": {"json"}, "inc": {"url-rels+aliases"}}, 256*1024)
	if e != nil {
		return nil, e
	}
	if value["id"] != id {
		return nil, errors.New("artist ID mismatch")
	}
	life := value["life-span"]
	if !tracksTruth(life) {
		life = map[string]any{}
	}
	info := map[string]any{"musicbrainz_id": id, "type": value["type"], "country": value["country"], "area": artistMap(value["area"])["name"], "life_span": life, "disambiguation": artistString(value["disambiguation"]), "biography": "", "image_url": nil}
	links := []any{map[string]any{"label": "MusicBrainz", "url": "https://musicbrainz.org/artist/" + id}}
	wiki, dataID := "", ""
	for _, v := range artistArray(value["relations"]) {
		r := artistMap(v)
		raw := artistString(artistMap(r["url"])["resource"])
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		host := u.Hostname()
		kind := artistString(r["type"])
		if kind == "wikipedia" && artistWikipediaHost.MatchString(host) {
			wiki = raw
		}
		if kind == "wikidata" && (host == "wikidata.org" || host == "www.wikidata.org") {
			parts := strings.Split(u.Path, "/")
			candidate := parts[len(parts)-1]
			if artistWikidataID.MatchString(candidate) {
				dataID = candidate
			}
		}
		label := map[string]string{"official homepage": "공식 사이트", "discogs": "Discogs", "wikidata": "Wikidata"}[kind]
		if label != "" && len(links) < 8 && artistSafeLink(raw) {
			links = append(links, map[string]any{"label": label, "url": raw})
		}
	}
	warning := false
	if wiki == "" && dataID != "" {
		data, err := m.read(ctx, "https://www.wikidata.org/w/api.php", url.Values{"action": {"wbgetentities"}, "ids": {dataID}, "props": {"sitelinks"}, "format": {"json"}}, 256*1024)
		if err != nil {
			warning = true
		} else {
			sites := artistMap(artistMap(artistMap(data["entities"])[dataID])["sitelinks"])
			for _, lang := range []string{"ko", "en", "ja"} {
				title := artistString(artistMap(sites[lang+"wiki"])["title"])
				if title != "" {
					wiki = "https://" + lang + ".wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(title, " ", "_"))
					break
				}
			}
		}
	}
	if wiki != "" {
		u, err := url.Parse(wiki)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !artistWikipediaHost.MatchString(u.Hostname()) || !strings.HasPrefix(u.Path, "/wiki/") {
			warning = true
		} else {
			title := strings.ReplaceAll(strings.TrimPrefix(u.Path, "/wiki/"), "_", " ")
			pages, err := m.read(ctx, "https://"+u.Hostname()+"/w/api.php", url.Values{"action": {"query"}, "prop": {"extracts|pageimages"}, "exintro": {"1"}, "explaintext": {"1"}, "exchars": {"4000"}, "piprop": {"thumbnail"}, "pithumbsize": {"512"}, "redirects": {"1"}, "format": {"json"}, "titles": {title}}, 256*1024)
			if err != nil {
				warning = true
			} else {
				for _, v := range artistMap(artistMap(pages["query"])["pages"]) {
					page := artistMap(v)
					info["biography"] = artistShort(page["extract"], 4000)
					image := artistString(artistMap(page["thumbnail"])["source"])
					if i, e := url.Parse(image); e == nil && i.Scheme == "https" && i.Hostname() == "upload.wikimedia.org" && i.User == nil {
						info["image_url"] = image
					}
					break
				}
				links = append(links, map[string]any{"label": "Wikipedia · CC BY-SA", "url": wiki})
			}
		}
	}
	if warning {
		info["warning"] = "Wikipedia 소개·사진을 가져오지 못했습니다."
	}
	info["links"] = links
	return info, nil
}

type artistInfoSnapshot struct {
	actor    principal
	id, mbid string
	updated  any
	profile  any
	detail   map[string]any
}

func (s *server) artistInfoSnapshot(ctx context.Context, auth, id, chosen string) (artistInfoSnapshot, error) {
	var snap artistInfoSnapshot
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return snap, e
	}
	defer tx.Rollback(ctx)
	snap.actor, e = s.authenticateAdmin(ctx, tx, auth)
	if e != nil {
		return snap, e
	}
	snap.detail, e = queryArtistDetail(ctx, tx, snap.actor, id)
	if e != nil {
		return snap, e
	}
	snap.id = snap.detail["id"].(string)
	snap.profile = snap.detail["info"]
	snap.updated = snap.detail["info_updated_at"]
	// queryArtistDetail retains raw JSON/pointers for the public response.
	raw, e := json.Marshal(snap.detail)
	if e != nil {
		return snap, e
	}
	var decoded map[string]any
	if e = tracksDecode(raw, &decoded); e != nil {
		return snap, e
	}
	snap.profile = decoded["info"]
	snap.updated = decoded["info_updated_at"]
	snap.mbid = chosen
	if snap.mbid == "" {
		snap.mbid = artistString(artistMap(snap.profile)["musicbrainz_id"])
		if snap.mbid == "" {
			snap.mbid = artistString(decoded["musicbrainz_id"])
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return snap, e
	}
	return snap, nil
}
func (s *server) artistInfoRequest(ctx context.Context, auth, id, query, chosen string, search bool) (any, error) {
	snap, e := s.artistInfoSnapshot(ctx, auth, id, chosen)
	if e != nil {
		return nil, e
	}
	if search {
		rows, err := s.artistMetadata.search(ctx, query)
		if err != nil {
			return nil, err
		}
		fresh, err := s.artistInfoSnapshot(ctx, auth, id, "")
		if err != nil {
			return nil, err
		}
		if fresh.id != snap.id {
			return nil, artistEditConflict()
		}
		return map[string]any{"candidates": rows}, nil
	}
	if snap.mbid == "" {
		return nil, &coreHTTPError{422, "아티스트 이름을 검색한 뒤 소개에 연결할 대상을 선택하세요."}
	}
	ident, err := tracksUUID(snap.mbid)
	if err != nil {
		return nil, &coreHTTPError{422, "아티스트 식별자가 올바르지 않습니다."}
	}
	if artistMap(snap.profile)["musicbrainz_id"] == ident {
		stamp, _ := snap.updated.(string)
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err == nil && at.After(time.Now().Add(-24*time.Hour)) {
			return snap.detail, nil
		}
	}
	if e = s.artistMetadata.acquire(); e != nil {
		return nil, e
	}
	defer s.artistMetadata.release()
	values, e := s.artistMetadata.fetchInfo(ctx, ident)
	if e != nil {
		return nil, &coreHTTPError{502, "아티스트 정보 서비스에 연결하지 못했습니다. 기존 정보는 유지됩니다."}
	}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	actor, e := s.authenticateAdmin(ctx, tx, auth)
	if e != nil {
		return nil, e
	}
	detail, e := queryArtistDetail(ctx, tx, actor, id)
	if e != nil {
		return nil, e
	}
	if detail["id"] != snap.id {
		return nil, artistEditConflict()
	}
	if _, e = tx.Exec(ctx, `SELECT id FROM artists WHERE id=$1 FOR UPDATE`, snap.id); e != nil {
		return nil, e
	}
	var previous []byte
	var at string
	e = tx.QueryRow(ctx, `SELECT "values",updated_at FROM artist_profiles WHERE artist_id=$1 FOR UPDATE`, snap.id).Scan(&previous, &at)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return nil, e
	}
	if e == nil {
		var v any
		if e = tracksDecode(previous, &v); e != nil {
			return nil, e
		}
		if !reflect.DeepEqual(snap.profile, v) || snap.updated != at {
			return nil, artistEditConflict()
		}
	} else if snap.profile != nil {
		return nil, artistEditConflict()
	}
	raw, e := json.Marshal(values)
	if e != nil {
		return nil, e
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, e = tx.Exec(ctx, `INSERT INTO artist_profiles(artist_id,"values",updated_at) VALUES($1,$2::json,$3) ON CONFLICT(artist_id) DO UPDATE SET "values"=excluded."values",updated_at=excluded.updated_at`, snap.id, string(raw), now); e != nil {
		return nil, e
	}
	result, e := queryArtistDetail(ctx, tx, actor, snap.id)
	if e != nil {
		return nil, e
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, e
	}
	return result, nil
}
func (s *server) serveArtistInfo(w http.ResponseWriter, r *http.Request) bool {
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(p) < 5 || len(p) > 6 || p[0] != "api" || p[1] != "browse" || p[2] != "artists" || p[4] != "info" || len(p) == 6 && p[5] != "search" {
		return false
	}
	if r.Method != http.MethodPost {
		return s.rejectCoreMethod(w, r, "POST")
	}
	raw, ok := readCoreJSONBodyLimit(r, 4096)
	original := raw
	id, e := tracksUUID(p[3])
	if e != nil {
		return s.rejectCoreValidationLimit(w, r, original, true, 4096)
	}
	var fields map[string]any
	search := len(p) == 6
	query, chosen := "", ""
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte(`{}`)
	}
	if !ok || !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil || len(fields) > 1 {
		e = artistEditInvalid()
	} else if search {
		q, valid := fields["query"].(string)
		if !valid || utf8.RuneCountInString(q) > 200 {
			e = artistEditInvalid()
		} else {
			query = documentStrip(q)
			if query == "" {
				e = artistEditInvalid()
			}
		}
	} else {
		for k, v := range fields {
			if k != "musicbrainz_id" {
				e = artistEditInvalid()
				break
			}
			if v != nil {
				a, ok := v.(string)
				if !ok {
					e = artistEditInvalid()
					break
				}
				chosen, e = tracksUUID(a)
				if e != nil {
					e = artistEditInvalid()
				}
			}
		}
	}
	if e != nil {
		return s.rejectCoreValidationLimit(w, r, original, true, 4096)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	result, e := s.artistInfoRequest(ctx, r.Header.Get("Authorization"), id, query, chosen, search)
	if e != nil {
		writeCoreFailure(w, r, e, "아티스트 정보를 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
