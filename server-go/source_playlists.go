package main

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type sourcePlaylistConnection struct {
	sourceRegistryRecord
	Username, Password string
}
type sourcePlaylistRow struct {
	Position int     `json:"position"`
	External string  `json:"external_id"`
	Title    string  `json:"title"`
	Asset    *string `json:"asset_id"`
	Status   string  `json:"status"`
}
type sourcePlaylistPreview struct {
	Source      string              `json:"source_id"`
	External    string              `json:"external_id"`
	Name        string              `json:"name"`
	Revision    string              `json:"revision"`
	Total       int                 `json:"total"`
	Matched     int                 `json:"matched"`
	Missing     int                 `json:"missing"`
	Unavailable int                 `json:"unavailable"`
	Rows        []sourcePlaylistRow `json:"rows"`
}

func sourcePlaylistError(status int, message string) error { return &coreHTTPError{status, message} }
func sourcePlaylistInvalid(message string) error           { return sourcePlaylistError(400, message) }
func sourcePlaylistText(v any, fallback string, max int) string {
	if !tracksTruth(v) {
		v = fallback
	}
	s, err := discoveryRuleString(v, false)
	if err != nil {
		s = fallback
	}
	r := []rune(s)
	if len(r) > max {
		r = r[:max]
	}
	return string(r)
}
func hasSourceGrant(actor principal, id string) bool {
	for _, v := range actor.Libraries {
		if v == id {
			return true
		}
	}
	return false
}
func (s *server) sourcePlaylistConnection(ctx context.Context, tx pgx.Tx, actor principal, in sourcePlaylistInput, locked bool) (sourcePlaylistConnection, error) {
	var c sourcePlaylistConnection
	if !hasSourceGrant(actor, in.Source) {
		return c, sourcePlaylistError(403, "음악 저장소 접근 권한이 없습니다.")
	}
	if locked {
		var id string
		if err := tx.QueryRow(ctx, `SELECT id FROM libraries WHERE id=$1 FOR SHARE`, in.Source).Scan(&id); err != nil {
			return c, sourcePlaylistError(404, "등록된 원격 음악 저장소를 찾을 수 없습니다.")
		}
	}
	query := `SELECT s.library_id,s.kind,s.url,s.username,s.credential,s.enabled,s.generation,l.name FROM remote_sources s JOIN libraries l ON l.id=s.library_id WHERE s.library_id=$1`
	if locked {
		query += " FOR SHARE OF s"
	}
	err := tx.QueryRow(ctx, query, in.Source).Scan(&c.id, &c.kind, &c.base, &c.username, &c.credential, &c.enabled, &c.generation, &c.name)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, sourcePlaylistError(404, "등록된 원격 음악 저장소를 찾을 수 없습니다.")
	}
	if err != nil {
		return c, err
	}
	if !c.enabled {
		return c, sourcePlaylistError(409, "음악 저장소 연결이 꺼져 있습니다.")
	}
	if c.kind != "navidrome" {
		return c, errMediaLegacy
	}
	if c.base, err = remoteSourceURL(c.base); err != nil {
		return c, sourcePlaylistError(409, "저장소 연결 주소를 다시 확인하세요.")
	}
	registered, err := remoteSourcePassword(s.mediaSecret, in.Source, c.credential)
	if err != nil {
		return c, err
	}
	if in.Configured {
		if subtle.ConstantTimeCompare([]byte(actor.Digest), []byte(hex.EncodeToString(s.adminDigest[:]))) != 1 {
			return c, sourcePlaylistError(403, "저장소에 등록한 계정은 관리자만 사용할 수 있습니다.")
		}
		c.Username, c.Password = c.username, registered
	} else {
		c.Username, c.Password = documentStrip(in.Username), in.Password
		if c.Username == "" || c.Password == "" {
			return c, sourcePlaylistError(400, "Navidrome 계정을 입력하세요.")
		}
	}
	return c, nil
}
func sameSourcePlaylistConnection(a, b sourcePlaylistConnection) bool {
	return a.id == b.id && a.base == b.base && a.username == b.username && a.credential == b.credential && a.generation == b.generation && a.enabled == b.enabled && a.Username == b.Username
}
func (s *server) sourcePlaylistProvider(ctx context.Context, c sourcePlaylistConnection, in sourcePlaylistInput, action string) (any, error) {
	method := "getPlaylist"
	params := url.Values{"id": {in.External}}
	if action == "list" {
		method = "getPlaylists"
		params = nil
	}
	result, err := sourceRegistryRead(ctx, s.remote, c.base, c.Username, c.Password, method, params, 30*time.Second)
	if err != nil {
		return nil, err
	}
	if action != "list" {
		body, ok := result["playlist"].(map[string]any)
		if !ok {
			return nil, sourcePlaylistInvalid("원본 재생목록 응답을 확인할 수 없습니다.")
		}
		return body, nil
	}
	container, exists := result["playlists"]
	if !exists {
		return []any{}, nil
	}
	fields, ok := container.(map[string]any)
	if !ok {
		return nil, sourcePlaylistInvalid("원본 재생목록 목록 응답이 올바르지 않습니다.")
	}
	entries, exists := fields["playlist"]
	if !exists {
		return []any{}, nil
	}
	list, ok := entries.([]any)
	if !ok || len(list) > 1000 {
		return nil, sourcePlaylistInvalid("원본 재생목록은 한 번에 최대 1,000개까지 표시합니다.")
	}
	items := make([]any, 0, len(list))
	for _, v := range list {
		item, ok := v.(map[string]any)
		if !ok {
			return nil, sourcePlaylistInvalid("원본 재생목록 목록 응답이 올바르지 않습니다.")
		}
		id, ok := item["id"].(string)
		if !ok || utf8.RuneCountInString(id) < 1 || utf8.RuneCountInString(id) > 500 {
			return nil, sourcePlaylistInvalid("원본 재생목록 목록 응답이 올바르지 않습니다.")
		}
		var count any
		if n, ok := item["songCount"].(json.Number); ok && !strings.ContainsAny(string(n), ".eE") {
			count = n
		}
		items = append(items, map[string]any{"id": id, "name": sourcePlaylistText(item["name"], "", 200), "song_count": count, "owner": sourcePlaylistText(item["owner"], "", 200), "readonly": tracksTruth(item["readonly"])})
	}
	return items, nil
}
func sourcePlaylistMap(ctx context.Context, tx pgx.Tx, in sourcePlaylistInput, body map[string]any, username string) (sourcePlaylistPreview, error) {
	p := sourcePlaylistPreview{Source: in.Source, External: in.External, Rows: []sourcePlaylistRow{}}
	if body["id"] != in.External {
		return p, sourcePlaylistInvalid("원본 재생목록 응답을 확인할 수 없습니다.")
	}
	entries := []any{}
	if v, exists := body["entry"]; exists {
		var ok bool
		entries, ok = v.([]any)
		if !ok {
			return p, sourcePlaylistInvalid("원본 재생목록은 최대 5,000곡까지 가져올 수 있습니다.")
		}
	}
	if len(entries) > 5000 {
		return p, sourcePlaylistInvalid("원본 재생목록은 최대 5,000곡까지 가져올 수 있습니다.")
	}
	if n, ok := body["songCount"].(json.Number); ok && !strings.ContainsAny(string(n), ".eE") {
		v, e := tracksInteger(n, false)
		if e != nil || !v.IsInt64() || v.Int64() != int64(len(entries)) {
			return p, sourcePlaylistInvalid("원본 재생목록의 곡 수와 항목 수가 다릅니다. 다시 확인하세요.")
		}
	}
	ids := make([]string, len(entries))
	for i, v := range entries {
		item, ok := v.(map[string]any)
		if !ok {
			return p, sourcePlaylistInvalid("원본 재생목록에 잘못된 곡 ID가 있습니다.")
		}
		id, ok := item["id"].(string)
		if !ok || utf8.RuneCountInString(id) < 1 || utf8.RuneCountInString(id) > 500 {
			return p, sourcePlaylistInvalid("원본 재생목록에 잘못된 곡 ID가 있습니다.")
		}
		ids[i] = id
	}
	mapped := map[string][2]string{}
	if len(ids) > 0 {
		rows, err := tx.Query(ctx, `SELECT r.external_id,a.id,a.status FROM remote_assets r JOIN file_assets a ON a.id=r.asset_id WHERE r.source_id=$1 AND a.library_id=$1 AND r.external_id=ANY($2::varchar[])`, in.Source, ids)
		if err != nil {
			return p, err
		}
		for rows.Next() {
			var id, asset, status string
			if err = rows.Scan(&id, &asset, &status); err != nil {
				rows.Close()
				return p, err
			}
			mapped[id] = [2]string{asset, status}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return p, err
		}
	}
	tuples := make([]any, len(entries))
	for i, id := range ids {
		item := entries[i].(map[string]any)
		row := sourcePlaylistRow{Position: i + 1, External: id, Title: sourcePlaylistText(item["title"], "", 500), Status: "missing"}
		if v, ok := mapped[id]; ok {
			asset := v[0]
			row.Asset = &asset
			row.Status = "matched"
			p.Matched++
			if v[1] != "available" {
				row.Status = "unavailable"
				p.Unavailable++
			}
		} else {
			p.Missing++
		}
		var asset any
		if row.Asset != nil {
			asset = *row.Asset
		}
		tuples[i] = []any{id, asset, row.Status}
		p.Rows = append(p.Rows, row)
	}
	p.Name = sourcePlaylistText(body["name"], "Navidrome 재생목록", 200)
	p.Total = len(entries)
	var err error
	p.Revision, err = sourcePlaylistRevision([]any{in.Source, in.External, username, p.Name, tuples})
	return p, err
}
func (p sourcePlaylistPreview) entries() []string {
	ids := []string{}
	for _, r := range p.Rows {
		if r.Asset != nil {
			ids = append(ids, *r.Asset)
		}
	}
	return ids
}
func sourcePlaylistReceipt(ctx context.Context, tx pgx.Tx, user, operation string) (map[string]any, string, error) {
	var raw []byte
	var hash string
	err := tx.QueryRow(ctx, `SELECT result,request_hash FROM playlist_receipts WHERE user_id=$1 AND operation_id=$2`, user, operation).Scan(&raw, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	var result map[string]any
	if tracksDecode(raw, &result) != nil {
		return nil, "", sourcePlaylistError(409, "같은 변경 ID가 다른 작업에 사용됐습니다.")
	}
	return result, hash, nil
}
func sourcePlaylistReceiptEntries(result map[string]any) ([]string, error) {
	values, ok := result["entries"].([]any)
	if !ok {
		return nil, sourcePlaylistError(409, "같은 변경 ID가 다른 작업에 사용됐습니다.")
	}
	ids := make([]string, len(values))
	for i, v := range values {
		var valid bool
		ids[i], valid = v.(string)
		if !valid {
			return nil, sourcePlaylistError(409, "같은 변경 ID가 다른 작업에 사용됐습니다.")
		}
	}
	return ids, nil
}
func sourcePlaylistCommit(ctx context.Context, tx pgx.Tx, actor principal, in sourcePlaylistInput, entries []string) (any, error) {
	return commitOfflinePlaylist(ctx, tx, actor, in.Playlist, offlinePlaylistInput{
		User: actor.User, Operation: in.Operation, Version: big.NewInt(in.Version),
		Definition: playlistInput{Name: in.Name, Kind: "STATIC", Entries: entries, SortBy: "title", Limit: 100},
		Origin:     map[string]any{"source_id": in.Source, "external_id": in.External, "preview_revision": in.Revision, "skip_unmatched": in.Skip},
	})
}
func (s *server) sourcePlaylistRequest(ctx context.Context, authorization string, in sourcePlaylistInput, action string) (any, error) {
	if s.remote == nil {
		return nil, errMediaLegacy
	}
	read, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer read.Rollback(ctx)
	actor, err := s.authenticate(ctx, read, authorization)
	if err != nil {
		return nil, err
	}
	before, err := s.sourcePlaylistConnection(ctx, read, actor, in, false)
	if err != nil {
		return nil, err
	}
	var replay map[string]any
	if action == "copy" {
		replay, _, err = sourcePlaylistReceipt(ctx, read, actor.User, in.Operation)
		if err != nil {
			return nil, err
		}
	}
	if err = read.Commit(ctx); err != nil {
		return nil, err
	}
	var provider any
	if replay == nil {
		provider, err = s.sourcePlaylistProvider(ctx, before, in, action)
		if err != nil {
			return nil, err
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err = s.authenticate(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	current, err := s.sourcePlaylistConnection(ctx, tx, actor, in, action == "copy" || action == "attach")
	if err != nil {
		return nil, err
	}
	if !sameSourcePlaylistConnection(before, current) {
		return nil, sourcePlaylistError(409, "음악 저장소 연결이 바뀌었습니다. 다시 확인하세요.")
	}
	var result any
	if action == "list" {
		result = provider
	} else if replay != nil {
		entries, e := sourcePlaylistReceiptEntries(replay)
		if e != nil {
			return nil, e
		}
		result, err = sourcePlaylistCommit(ctx, tx, actor, in, entries)
	} else {
		preview, e := sourcePlaylistMap(ctx, tx, in, provider.(map[string]any), current.Username)
		if e != nil {
			return nil, e
		}
		if action == "preview" {
			result = preview
		} else {
			if preview.Revision != in.Revision {
				return nil, sourcePlaylistError(409, "원본 목록 또는 Core 곡 연결이 바뀌었습니다. 다시 미리 보세요.")
			}
			if preview.Missing > 0 && !in.Skip {
				return nil, sourcePlaylistError(422, "연결되지 않은 곡을 제외할지 확인하세요.")
			}
			if action == "copy" {
				result, err = sourcePlaylistCommit(ctx, tx, actor, in, preview.entries())
			} else {
				result, err = s.attachSourcePlaylist(ctx, tx, actor, in, preview, current)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, documentWriteError(err)
	}
	return result, nil
}
func (s *server) serveSourcePlaylists(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/source-playlists/"
	if s.remote == nil || !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, prefix), "/")
	action, id := "", ""
	if len(parts) == 1 && (parts[0] == "list" || parts[0] == "preview" || parts[0] == "copy") {
		if r.Method != http.MethodPost {
			return s.rejectCoreMethod(w, r, "POST")
		}
		action = parts[0]
	} else if parts[0] == "links" {
		if len(parts) == 1 {
			if r.Method != http.MethodGet {
				return s.rejectCoreMethod(w, r, "GET")
			}
			action = "links"
		} else if parts[1] != "" && (len(parts) == 2 || len(parts) == 3 && parts[2] == "refresh") {
			id = parts[1]
			if len(parts) == 3 {
				if r.Method != http.MethodPost {
					return s.rejectCoreMethod(w, r, "POST")
				}
				action = "refresh"
			} else {
				switch r.Method {
				case http.MethodPost:
					action = "attach"
				case http.MethodPut:
					action = "switch"
				case http.MethodDelete:
					action = "detach"
				default:
					return s.rejectCoreMethod(w, r, "POST, PUT, DELETE")
				}
			}
		}
	}
	if action == "" {
		return false
	}
	var in sourcePlaylistInput
	var enabled bool
	var raw []byte
	if action == "list" || action == "preview" || action == "copy" || action == "attach" {
		var ok bool
		raw, ok = readCoreJSONBody(r)
		if !ok {
			return s.rejectCoreValidation(w, r, raw, false)
		}
		var err error
		in, err = parseSourcePlaylistInput(raw, action)
		if err != nil {
			return s.rejectCoreValidation(w, r, raw, false)
		}
	} else if action == "switch" {
		var ok bool
		raw, ok = readCoreJSONBody(r)
		var f map[string]any
		if !ok || tracksDecode(raw, &f) != nil || len(f) != 1 {
			return s.rejectCoreValidation(w, r, raw, false)
		}
		var err error
		v, exists := f["auto_enabled"]
		enabled, err = tracksBool(v)
		if !exists || err != nil {
			return s.rejectCoreValidation(w, r, raw, false)
		}
	}
	if id != "" {
		var err error
		id, err = tracksUUID(id)
		if err != nil {
			return s.rejectCoreValidation(w, r, raw, false)
		}
		if action == "attach" {
			in.Playlist = id
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	var result any
	var err error
	if action == "links" || action == "switch" || action == "detach" {
		result, err = s.manageSourcePlaylistLink(ctx, r.Header.Get("Authorization"), id, action, enabled)
	} else if action == "refresh" {
		result, err = s.refreshOwnedSourcePlaylist(ctx, r.Header.Get("Authorization"), id)
	} else {
		result, err = s.sourcePlaylistRequest(ctx, r.Header.Get("Authorization"), in, action)
	}
	if err != nil {
		writeCoreFailure(w, r, err, "원격 재생목록을 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
