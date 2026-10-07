package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type stateImportConnection struct {
	Base, Username, Password, Mode, Instance string
	Registered                               *sourcePlaylistConnection
}

func (s *server) stateImportConnection(ctx context.Context, tx pgx.Tx, actor principal, in stateImportInput, locked bool) (stateImportConnection, error) {
	c := stateImportConnection{Mode: "path"}
	if !hasLibrary(actor.Libraries, in.Library) {
		return c, &coreHTTPError{403, "음악 폴더에 접근할 수 없습니다."}
	}
	var registered bool
	if e := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM remote_sources WHERE library_id=$1)`, in.Library).Scan(&registered); e != nil {
		return c, e
	}
	if registered {
		if strings.TrimSpace(in.URL) != "" {
			return c, &coreHTTPError{400, "등록된 저장소의 주소는 변경할 수 없습니다."}
		}
		if strings.TrimSpace(in.Root) != "" {
			return c, &coreHTTPError{400, "원격 저장소는 음악 폴더 경로 대신 곡 ID로 연결합니다."}
		}
		conn, e := s.sourcePlaylistConnection(ctx, tx, actor, sourcePlaylistInput{Source: in.Library, Configured: in.Configured, Username: in.Username, Password: in.Password}, locked)
		if e != nil {
			return c, e
		}
		c.Registered = &conn
		c.Base, c.Username, c.Password, c.Mode = conn.base, conn.Username, conn.Password, "external_id"
	} else {
		config := standaloneSettings{}
		if s.lifecycle != nil {
			config = s.lifecycle.config
		}
		admin := actor.Digest == hex.EncodeToString(s.adminDigest[:])
		if !admin && (in.Configured || config.navidromeURL == "" || strings.TrimRight(strings.TrimSpace(in.URL), "/") != strings.TrimRight(config.navidromeURL, "/")) {
			return c, &coreHTTPError{403, "관리자가 등록한 Navidrome 주소에 본인 계정으로 연결하세요."}
		}
		c.Base, c.Username, c.Password = strings.TrimRight(strings.TrimSpace(in.URL), "/"), strings.TrimSpace(in.Username), in.Password
		if in.Configured {
			c.Base, c.Username, c.Password = config.navidromeURL, config.navidromeUser, config.navidromePassword
		}
		if strings.TrimRight(c.Base, "/") == strings.TrimRight(config.navidromeURL, "/") {
			c.Mode = "provider_id"
		}
	}
	var e error
	c.Base, e = sourceRegistryURL(c.Base)
	if e != nil || c.Username == "" || c.Password == "" {
		return c, stateImportInvalid("Navidrome 주소와 계정을 확인하세요. 주소에는 사용자 정보·쿼리를 넣을 수 없습니다.")
	}
	if in.Configured && !registered {
		c.Instance = discoveryInstance
	} else {
		hash, e := stateImportDigest([]any{strings.TrimRight(c.Base, "/"), c.Username, in.Library})
		if e != nil {
			return c, e
		}
		c.Instance = "navidrome:" + hash
	}
	return c, nil
}
func (s *server) stateImportSongs(parent context.Context, c stateImportConnection) ([]any, error) {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	rows := []any{}
	seen := map[string]bool{}
	for offset := 0; offset <= stateImportMaxRows; offset += 500 {
		root, e := sourceRegistryRead(ctx, s.remote, c.Base, c.Username, c.Password, "search3", url.Values{"query": {""}, "songCount": {"500"}, "songOffset": {strconv.Itoa(offset)}, "albumCount": {"0"}, "artistCount": {"0"}}, 0)
		if e != nil {
			return nil, &coreHTTPError{502, "Navidrome 목록을 읽지 못했습니다. 연결과 계정을 확인하세요."}
		}
		var songs []any
		if v := root["searchResult3"]; v != nil {
			container, ok := v.(map[string]any)
			if !ok {
				return nil, &coreHTTPError{502, "Navidrome 곡 목록 형식이 올바르지 않습니다."}
			}
			if value := container["song"]; value != nil {
				songs, ok = value.([]any)
				if !ok || len(songs) > 500 {
					return nil, &coreHTTPError{502, "Navidrome 곡 목록 형식이 올바르지 않습니다."}
				}
			}
		}
		if len(songs) == 0 {
			break
		}
		for _, v := range songs {
			if len(rows) >= stateImportMaxRows {
				return nil, stateImportInvalid("한 번에 50,000곡까지 가져올 수 있습니다.")
			}
			song, ok := v.(map[string]any)
			if !ok {
				return nil, &coreHTTPError{502, "Navidrome 곡 목록 형식이 올바르지 않습니다."}
			}
			values := map[string]any{"favorite": tracksTruth(song["starred"]), "rating": song["userRating"], "count": song["playCount"], "last": song["played"]}
			state, issues := stateImportValues(values, 5, "ymd", 0)
			path := ""
			if tracksTruth(song["path"]) {
				path = stateImportText(song["path"])
			}
			external, valid := song["id"].(string)
			if c.Mode == "external_id" && (!valid || len([]rune(external)) < 1 || len([]rune(external)) > 500) {
				issues = append(issues, "올바르지 않은 원격 곡 ID")
			}
			if path == "" && c.Mode == "path" || len([]rune(path)) > 4000 {
				issues = append(issues, "파일 경로 없음 또는 너무 긴 경로")
			}
			if valid && external != "" {
				if seen[external] {
					return nil, &coreHTTPError{502, "Navidrome 곡 목록이 반복됐습니다. 다시 확인하세요."}
				}
				seen[external] = true
			}
			var id any
			if c.Mode != "path" {
				id = song["id"]
			}
			title := ""
			if tracksTruth(song["title"]) {
				title = stateImportText(song["title"])
			}
			rows = append(rows, map[string]any{"row": int64(len(rows) + 1), "path": m3uTruncate(path, 4000), "external_id": id, "title": m3uTruncate(title, 500), "values": state, "errors": issues})
		}
	}
	if len(rows) == 0 {
		return nil, stateImportInvalid("Navidrome 계정에 표시되는 곡이 없습니다.")
	}
	return rows, nil
}
func (s *server) previewStateImport(ctx context.Context, auth, provider string, in stateImportInput) (map[string]any, error) {
	var rows []any
	var fields []string
	source, instance, mode := "", "", "path"
	var before stateImportConnection
	if provider == "musicbee" {
		// The original auth dependency runs before any file decoding. Do not
		// parse a potentially large document for an unauthenticated caller.
		read, e := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadOnly})
		if e != nil {
			return nil, e
		}
		_, e = s.stateImportActor(ctx, read, auth, false)
		_ = read.Rollback(ctx)
		if e != nil {
			return nil, e
		}
		if strings.TrimSpace(in.Source) == "" {
			return nil, stateImportInvalid("기록 이름을 입력하세요.")
		}
		var kind string
		rows, fields, kind, e = parseMusicBeeDocument(in)
		if e != nil {
			return nil, e
		}
		source = "MusicBee " + kind
		hash, e := stateImportDigest([]any{in.Library, strings.TrimSpace(in.Source)})
		if e != nil {
			return nil, e
		}
		instance = "musicbee:" + hash
	} else {
		read, e := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if e != nil {
			return nil, e
		}
		actor, e := s.stateImportActor(ctx, read, auth, false)
		if e == nil {
			before, e = s.stateImportConnection(ctx, read, actor, in, false)
		}
		if e == nil {
			e = read.Commit(ctx)
		} else {
			_ = read.Rollback(ctx)
		}
		if e != nil {
			return nil, e
		}
		rows, e = s.stateImportSongs(ctx, before)
		if e != nil {
			return nil, e
		}
		fields = []string{"favorite", "rating", "count", "last"}
		source, instance, mode = "Navidrome", before.Instance, before.Mode
		if in.Configured && in.Root == "" && before.Registered == nil && s.lifecycle != nil {
			in.Root = s.lifecycle.config.navidromeMusicRoot
		}
	}
	write, e := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if e != nil {
		return nil, e
	}
	defer write.Rollback(ctx)
	actor, e := s.stateImportActor(ctx, write, auth, true)
	if e != nil {
		return nil, e
	}
	if provider == "musicbee" {
		var remote bool
		if e = write.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM remote_sources WHERE library_id=$1)`, in.Library).Scan(&remote); e != nil {
			return nil, e
		}
		if remote {
			return nil, &coreHTTPError{400, "MusicBee 파일은 Core의 로컬 음악 폴더에 연결하세요."}
		}
	} else {
		current, e := s.stateImportConnection(ctx, write, actor, in, true)
		if e != nil {
			return nil, e
		}
		if before.Registered != nil && (current.Registered == nil || !sameSourcePlaylistConnection(*before.Registered, *current.Registered)) {
			return nil, sourceRegistryConflict()
		}
		if current.Base != before.Base || current.Username != before.Username || current.Instance != before.Instance {
			return nil, sourceRegistryConflict()
		}
	}
	result, e := createStateImport(ctx, write, actor, in, rows, fields, source, instance, mode)
	if e == nil {
		e = write.Commit(ctx)
	}
	return result, e
}
func (s *server) stateImportStatus(ctx context.Context, tx pgx.Tx, actor principal) (map[string]any, error) {
	rows, e := tx.Query(ctx, `SELECT service,library_id,imported_at,summary FROM state_import_receipts WHERE user_id=$1 AND library_id=ANY($2::varchar[]) ORDER BY imported_at DESC`, actor.User, actor.Libraries)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	items := []any{}
	for rows.Next() {
		var service, library, stamp string
		var raw []byte
		if e = rows.Scan(&service, &library, &stamp, &raw); e != nil {
			return nil, e
		}
		item := map[string]any{}
		if e = tracksDecode(raw, &item); e != nil {
			return nil, e
		}
		item["service"], item["library_id"], item["imported_at"] = service, library, stamp
		items = append(items, item)
	}
	return map[string]any{"items": items}, rows.Err()
}
func (s *server) serveStateImports(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 2 || parts[0] != "api" || (parts[1] != "imports" && parts[1] != "import-options") {
		return false
	}
	options := len(parts) == 2 && parts[1] == "import-options"
	status := len(parts) == 3 && parts[1] == "imports" && parts[2] == "status"
	preview := len(parts) == 4 && parts[1] == "imports" && (parts[2] == "musicbee" || parts[2] == "navidrome") && parts[3] == "preview"
	get := len(parts) == 3 && parts[1] == "imports" && parts[2] != "" && !status
	apply := len(parts) == 4 && parts[1] == "imports" && parts[2] != "" && parts[3] == "apply"
	if !options && !status && !preview && !get && !apply {
		return false
	}
	method := http.MethodGet
	if preview || apply {
		method = http.MethodPost
	}
	if r.Method != method {
		return s.rejectCoreMethod(w, r, method)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 110*time.Second)
	defer cancel()
	auth := r.Header.Get("Authorization")
	var result any
	var e error
	if preview {
		raw, ok := readCoreJSONBodyLimit(r, 24<<20)
		in, err := parseStateImportInput(raw, parts[2])
		if !ok || err != nil {
			return s.rejectCoreValidationLimit(w, r, raw, false, 24<<20)
		}
		result, e = s.previewStateImport(ctx, auth, parts[2], in)
	} else {
		var id, revision string
		var raw []byte
		if apply {
			var ok bool
			raw, ok = readCoreJSONBodyLimit(r, 65536)
			if !ok {
				return s.rejectCoreValidationLimit(w, r, raw, false, 65536)
			}
		}
		var skip bool
		offset := 0
		show := "all"
		if get || apply {
			id, e = tracksUUID(parts[2])
			if e != nil {
				return s.rejectCoreValidationLimit(w, r, raw, false, 65536)
			}
		}
		if get && e == nil {
			if raw := r.URL.Query().Get("offset"); raw != "" {
				offset, e = strconv.Atoi(raw)
				if e != nil || offset < 0 {
					return s.rejectCoreValidation(w, r, nil, false)
				}
			}
			if raw := r.URL.Query().Get("show"); raw != "" {
				show = raw
			}
			if show != "all" && show != "skipped" {
				return s.rejectCoreValidation(w, r, nil, false)
			}
		}
		if apply && e == nil {
			v, err := m3uFields(raw, "revision", "skip_unmatched")
			if err != nil {
				return s.rejectCoreValidationLimit(w, r, raw, false, 65536)
			} else {
				revision, _ = v["revision"].(string)
				if !offlineHash.MatchString(revision) {
					return s.rejectCoreValidationLimit(w, r, raw, false, 65536)
				}
				if value, exists := v["skip_unmatched"]; exists {
					var ok bool
					skip, ok = value.(bool)
					if !ok {
						return s.rejectCoreValidationLimit(w, r, raw, false, 65536)
					}
				}
			}
		}
		if e == nil {
			tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
			if err != nil {
				e = err
			} else {
				defer tx.Rollback(ctx)
				actor, err := s.stateImportActor(ctx, tx, auth, apply)
				e = err
				if e == nil {
					switch {
					case options:
						config := standaloneSettings{}
						if s.lifecycle != nil {
							config = s.lifecycle.config
						}
						admin := actor.Digest == hex.EncodeToString(s.adminDigest[:])
						base := ""
						if !admin {
							base = config.navidromeURL
						}
						result = map[string]any{"admin": admin, "navidrome_configured": config.navidromeURL != "", "navidrome_url": base}
					case status:
						result, e = s.stateImportStatus(ctx, tx, actor)
					case get:
						var job stateImportJob
						job, e = readStateImport(ctx, tx, actor, id, false)
						if e == nil {
							result = stateImportReport(job, offset, show)
						}
					case apply:
						result, e = applyStateImport(ctx, tx, actor, id, revision, skip)
					}
				}
				if e == nil {
					e = tx.Commit(ctx)
				}
			}
		}
	}
	if e != nil {
		if errors.Is(e, errMediaLegacy) {
			e = &coreHTTPError{400, "저장소 연결 설정을 확인하세요."}
		}
		writeCoreFailure(w, r, e, "가져오기 기록을 처리하지 못했습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
