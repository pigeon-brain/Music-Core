package main

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

func (s *server) legacyNavConfig() (standaloneSettings, error) {
	if s.lifecycle == nil || s.lifecycle.config.navidromeURL == "" {
		return standaloneSettings{}, &coreHTTPError{409, "서버에 Navidrome 연결 정보를 설정하세요."}
	}
	return s.lifecycle.config, nil
}
func (s *server) legacyNavAuthenticate(ctx context.Context, auth string) error {
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	_, e = s.authenticateAdmin(ctx, tx, auth)
	return e
}
func legacyNavRows(value any) ([]map[string]any, error) {
	if value == nil {
		return []map[string]any{}, nil
	}
	rows, ok := value.([]any)
	if !ok {
		return nil, sourcePlaylistInvalid("Navidrome 응답 형식이 올바르지 않습니다.")
	}
	out := make([]map[string]any, 0, len(rows))
	for _, v := range rows {
		m, ok := v.(map[string]any)
		id, valid := m["id"].(string)
		if !ok || !valid || id == "" || utf8.RuneCountInString(id) > 200 {
			return nil, sourcePlaylistInvalid("Navidrome 곡·목록 ID를 확인할 수 없습니다.")
		}
		out = append(out, m)
	}
	return out, nil
}
func (s *server) legacyNavCall(ctx context.Context, c standaloneSettings, method string, args url.Values) (map[string]any, error) {
	return sourceRegistryCall(ctx, s.remote, c.navidromeURL, c.navidromeUser, c.navidromePassword, method, args)
}
func (s *server) legacyNavSongs(ctx context.Context, c standaloneSettings) ([]map[string]any, error) {
	out := []map[string]any{}
	seen := map[string]bool{}
	bytes := 0
	for offset := 0; offset < 1000000; offset += 500 {
		root, e := s.legacyNavCall(ctx, c, "search3", url.Values{"query": {""}, "songCount": {"500"}, "songOffset": {strconv.Itoa(offset)}, "albumCount": {"0"}, "artistCount": {"0"}})
		if e != nil {
			return nil, e
		}
		container := map[string]any{}
		if v, exists := root["searchResult3"]; exists {
			var ok bool
			container, ok = v.(map[string]any)
			if !ok {
				return nil, sourcePlaylistInvalid("Navidrome 검색 응답 형식이 올바르지 않습니다.")
			}
		}
		rows, e := legacyNavRows(container["song"])
		if e != nil {
			return nil, e
		}
		if len(rows) == 0 {
			return out, nil
		}
		for _, song := range rows {
			id := song["id"].(string)
			if seen[id] {
				return nil, sourcePlaylistInvalid("Navidrome 검색 결과가 반복됐습니다. 이번 동기화를 취소합니다.")
			}
			seen[id] = true
			if path, exists := song["path"]; exists && path != nil {
				if _, ok := path.(string); !ok {
					return nil, sourcePlaylistInvalid("Navidrome 곡 경로 형식이 올바르지 않습니다.")
				}
			}
			raw, e := json.Marshal(song)
			if e != nil {
				return nil, e
			}
			bytes += len(raw) + 128
			if len(out) >= 1000000 || bytes > 32<<20 {
				return nil, sourcePlaylistInvalid("동기화 검색 스냅샷 한도를 초과했습니다.")
			}
			out = append(out, song)
		}
	}
	return nil, sourcePlaylistInvalid("한 번에 가져올 수 있는 곡 수를 초과했습니다.")
}

// Original verification streams into SHA-256; nothing is saved or written to
// the upstream. Explicit raw prevents Navidrome's optional automatic download
// transcoding from changing the bytes used as alias evidence.
func (s *server) legacyNavOriginal(parent context.Context, c standaloneSettings, id string, asset legacyNavAsset) (bool, error) {
	expected, e := strconv.ParseInt(asset.Size, 10, 64)
	if e != nil || expected <= 0 {
		return false, nil
	}
	u, e := url.Parse(c.navidromeURL)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "http" && u.Scheme != "https" {
		return false, sourceRegistryFailure("InvalidURL")
	}
	owned, release, e := s.remote.requestContext(parent)
	if e != nil {
		return false, e
	}
	defer release()
	ctx, cancel := context.WithTimeout(owned, 60*time.Second)
	defer cancel()
	select {
	case s.remote.probes <- struct{}{}:
		defer func() { <-s.remote.probes }()
	case <-ctx.Done():
		return false, sourceRegistryFailure("ReadTimeout")
	}
	var entropy [12]byte
	if _, e = rand.Read(entropy[:]); e != nil {
		return false, errors.New("original verification entropy unavailable")
	}
	salt := hex.EncodeToString(entropy[:])
	token := md5.Sum([]byte(c.navidromePassword + salt))
	form := url.Values{"u": {c.navidromeUser}, "t": {hex.EncodeToString(token[:])}, "s": {salt}, "v": {"1.16.1"}, "c": {"MusicCore"}, "f": {"json"}, "id": {id}, "format": {"raw"}}
	r, e := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.navidromeURL, "/")+"/rest/download.view", strings.NewReader(form.Encode()))
	if e != nil {
		return false, sourceRegistryFailure("InvalidURL")
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept-Encoding", "identity")
	client := *s.remote.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var expired atomic.Bool
	timer := time.AfterFunc(5*time.Second, func() { expired.Store(true); cancel() })
	response, e := client.Do(r)
	timer.Stop()
	failure := func() error {
		if parent.Err() != nil {
			return parent.Err()
		}
		if owned.Err() != nil {
			return owned.Err()
		}
		if expired.Load() || ctx.Err() != nil {
			return sourceRegistryFailure("ReadTimeout")
		}
		return sourceRegistryFailure("RemoteProtocolError")
	}
	if e != nil {
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		return false, failure()
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return false, sourceRegistryFailure("HTTPStatusError")
	}
	ct := strings.ToLower(response.Header.Get("Content-Type"))
	if strings.Contains(ct, "xml") || strings.Contains(ct, "json") {
		return false, nil
	}
	if length := response.Header.Get("Content-Length"); length != "" && length != strconv.FormatInt(expected, 10) {
		return false, nil
	}
	reader := &sourceRegistryReader{reader: response.Body, cancel: cancel, expired: &expired}
	hash := sha256.New()
	var total int64
	buffer := make([]byte, 64<<10)
	for {
		// At most one byte beyond expected, including an int64-max declared size.
		remaining := expected - total
		want := int64(len(buffer))
		if remaining < want {
			want = remaining + 1
		}
		n, err := reader.Read(buffer[:int(want)])
		if int64(n) > remaining {
			return false, nil
		}
		total += int64(n)
		_, _ = hash.Write(buffer[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return false, failure()
		}
		if e = ctx.Err(); e != nil {
			return false, failure()
		}
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	return total == expected && subtle.ConstantTimeCompare([]byte(actual), []byte(asset.Hash)) == 1, nil
}

func (s *server) legacyNavRead(ctx context.Context, auth, action string) (any, error) {
	if e := s.legacyNavAuthenticate(ctx, auth); e != nil {
		return nil, e
	}
	c, e := s.legacyNavConfig()
	if e != nil {
		return nil, e
	}
	var ping map[string]any
	if action == "probe" {
		ping, e = s.legacyNavCall(ctx, c, "ping", nil)
		if e != nil {
			return nil, e
		}
	}
	root, e := s.legacyNavCall(ctx, c, "getPlaylists", nil)
	if e != nil {
		return nil, e
	}
	container := map[string]any{}
	if v, exists := root["playlists"]; exists {
		var ok bool
		container, ok = v.(map[string]any)
		if !ok {
			return nil, sourcePlaylistInvalid("Navidrome 목록 응답 형식이 올바르지 않습니다.")
		}
	}
	rows, e := legacyNavRows(container["playlist"])
	if e != nil {
		return nil, e
	}
	if e = s.legacyNavAuthenticate(ctx, auth); e != nil {
		return nil, e
	}
	if action == "probe" {
		return map[string]any{"connected": true, "server_version": ping["serverVersion"], "api_version": ping["version"], "playlist_count": len(rows), "checked": []string{"ping", "getPlaylists"}, "writes_performed": false}, nil
	}
	out := []any{}
	for _, p := range rows {
		name, ok := p["name"].(string)
		if !ok {
			return nil, sourcePlaylistInvalid("Navidrome 목록 이름이 올바르지 않습니다.")
		}
		count, ok := p["songCount"]
		if !ok {
			count = 0
		}
		out = append(out, map[string]any{"id": p["id"], "name": name, "song_count": count, "owner": "navidrome"})
	}
	return out, nil
}
func (s *server) legacyNavCopy(ctx context.Context, auth, external string) (any, error) {
	if e := s.legacyNavAuthenticate(ctx, auth); e != nil {
		return nil, e
	}
	c, e := s.legacyNavConfig()
	if e != nil {
		return nil, e
	}
	root, e := s.legacyNavCall(ctx, c, "getPlaylist", url.Values{"id": {external}})
	if e != nil {
		return nil, e
	}
	body, ok := root["playlist"].(map[string]any)
	if !ok {
		return nil, sourcePlaylistInvalid("Navidrome 목록 응답을 확인할 수 없습니다.")
	}
	songs, e := legacyNavRows(body["entry"])
	if e != nil {
		return nil, e
	}
	if len(songs) > 5000 {
		return nil, sourcePlaylistInvalid("Core 목록은 최대 5000곡까지 지원합니다.")
	}
	name := "Navidrome 목록"
	if v, exists := body["name"]; exists {
		name, ok = v.(string)
		if !ok {
			return nil, sourcePlaylistInvalid("Navidrome 목록 이름이 올바르지 않습니다.")
		}
	}
	name += " · 가져온 사본"
	if utf8.RuneCountInString(name) > 200 {
		return nil, sourcePlaylistInvalid("Core 목록 이름은 최대 200자까지 지원합니다.")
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
	externals := []string{}
	for _, song := range songs {
		externals = append(externals, song["id"].(string))
	}
	rows, e := tx.Query(ctx, `SELECT external_id,asset_id FROM provider_mappings WHERE instance=$1 AND external_id=ANY($2::varchar[]) ORDER BY external_id FOR SHARE`, discoveryInstance, externals)
	if e != nil {
		return nil, e
	}
	mappings := map[string]string{}
	for rows.Next() {
		var id, asset string
		if e = rows.Scan(&id, &asset); e != nil {
			break
		}
		mappings[id] = asset
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return nil, e
	}
	entries := []string{}
	for _, id := range externals {
		asset, ok := mappings[id]
		if !ok {
			return nil, &coreHTTPError{409, "원본 목록의 곡이 Core에 연결되지 않았습니다. 먼저 라이브러리 스캔과 Navidrome 연결을 실행하세요."}
		}
		entries = append(entries, asset)
	}
	if e = playlistReferences(ctx, tx, actor, entries); e != nil {
		return nil, e
	}
	id, e := documentID()
	if e != nil {
		return nil, e
	}
	encoded, e := json.Marshal(entries)
	if e != nil {
		return nil, e
	}
	_, e = tx.Exec(ctx, `INSERT INTO playlists(id,owner_id,name,kind,rule,entries,sort_by,"limit",version) VALUES($1,$2,$3,'STATIC','null'::json,$4::json,'title',100,1)`, id, actor.User, name, string(encoded))
	if e != nil {
		return nil, documentWriteError(e)
	}
	stored, e := scanPlaylist(tx.QueryRow(ctx, `SELECT `+playlistColumns+` FROM playlists WHERE id=$1`, id))
	if e != nil {
		return nil, e
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, documentWriteError(e)
	}
	return &stored.playlistDocument, nil
}
func (s *server) serveLegacyNavidrome(w http.ResponseWriter, r *http.Request) bool {
	// Keep pilot fallback settings and authentication on its Python listener.
	if s.upstream != nil {
		return false
	}
	const prefix = "/api/providers/navidrome/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	action := strings.TrimPrefix(r.URL.Path, prefix)
	external := ""
	valid := action == "probe" && r.Method == http.MethodPost || action == "sync" && r.Method == http.MethodPost || action == "playlists" && r.Method == http.MethodGet
	parts := strings.Split(action, "/")
	if len(parts) == 3 && parts[0] == "playlists" && parts[1] != "" && parts[2] == "copy" && r.Method == http.MethodPost {
		valid = true
		external = parts[1]
		action = "copy"
	}
	if !valid {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	var result any
	var e error
	auth := r.Header.Get("Authorization")
	if action == "sync" {
		raw, ok := readCoreJSONBody(r)
		var fields map[string]any
		library := ""
		verify := false
		if !ok || !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
			e = &coreHTTPError{422, "동기화 요청 형식이 올바르지 않습니다."}
		} else {
			var valid bool
			library, valid = fields["library_id"].(string)
			if !valid {
				e = &coreHTTPError{422, "library_id를 문자열로 입력하세요."}
			}
			for k, v := range fields {
				if e != nil {
					break
				}
				if k == "verify_duplicate_paths" {
					verify, e = tracksBool(v)
				} else if k != "library_id" {
					e = errors.New("unknown sync field")
				}
				if e != nil {
					break
				}
			}
			if e != nil {
				e = &coreHTTPError{422, "동기화 요청 형식이 올바르지 않습니다."}
			}
		}
		if e == nil {
			result, e = s.legacyNavSync(ctx, auth, library, verify)
		} else {
			return s.rejectCoreValidation(w, r, raw, true)
		}
	} else if action == "copy" {
		result, e = s.legacyNavCopy(ctx, auth, external)
	} else {
		result, e = s.legacyNavRead(ctx, auth, action)
	}
	if e != nil {
		writeCoreFailure(w, r, e, "Navidrome 가져오기를 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if action == "copy" {
		w.WriteHeader(201)
	}
	_ = json.NewEncoder(w).Encode(result)
	return true
}
