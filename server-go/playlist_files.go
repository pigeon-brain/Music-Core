package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/cases"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/unicode/norm"
)

const m3uMaxBytes = 2 * 1024 * 1024

type m3uMapping struct{ Library, Root string }
type m3uDocument struct {
	Content, Encoding, Folder string
	Relative                  *string
	Mappings                  []m3uMapping
}
type m3uImport struct {
	Document           m3uDocument
	Revision, Playlist string
	Choices            []any
	Skipped            bool
	Change             offlinePlaylistInput
}

func m3uInvalid(message string) error { return &coreHTTPError{422, message} }
func m3uText(v any, min, max int) (string, error) {
	t, ok := v.(string)
	if !ok || utf8.RuneCountInString(t) < min || utf8.RuneCountInString(t) > max {
		return "", m3uInvalid("재생목록 파일 형식이 올바르지 않습니다.")
	}
	return t, nil
}
func m3uFields(raw []byte, allowed ...string) (map[string]any, error) {
	var v map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &v) != nil || v == nil {
		return nil, m3uInvalid("재생목록 파일 형식이 올바르지 않습니다.")
	}
	keys := map[string]bool{}
	for _, key := range allowed {
		keys[key] = true
	}
	for key := range v {
		if !keys[key] {
			return nil, m3uInvalid("재생목록 파일 형식이 올바르지 않습니다.")
		}
	}
	return v, nil
}
func parseM3UMappings(value any) ([]m3uMapping, error) {
	if value == nil {
		return []m3uMapping{}, nil
	}
	entries, ok := value.([]any)
	if !ok || len(entries) > 32 {
		return nil, m3uInvalid("음악 폴더 연결은 32개까지 지원합니다.")
	}
	result := []m3uMapping{}
	for _, entry := range entries {
		v, ok := entry.(map[string]any)
		if !ok || len(v) != 2 {
			return nil, m3uInvalid("음악 폴더 연결 형식이 올바르지 않습니다.")
		}
		id, e := m3uText(v["library_id"], 1, 100)
		if e == nil {
			id, e = tracksUUID(id)
		}
		if e != nil {
			return nil, m3uInvalid("음악 폴더 ID가 올바르지 않습니다.")
		}
		root, e := m3uText(v["root"], 1, 2000)
		if e != nil {
			return nil, e
		}
		result = append(result, m3uMapping{id, root})
	}
	return result, nil
}
func parseM3UDocument(raw []byte) (m3uDocument, error) {
	in := m3uDocument{Encoding: "auto", Mappings: []m3uMapping{}}
	v, e := m3uFields(raw, "content_base64", "encoding", "relative_library_id", "playlist_folder", "mappings")
	if e != nil {
		return in, e
	}
	in.Content, e = m3uText(v["content_base64"], 0, 4*((m3uMaxBytes+2)/3))
	if e != nil {
		return in, e
	}
	if value, exists := v["encoding"]; exists {
		in.Encoding, e = m3uText(value, 1, 20)
		if e != nil {
			return in, e
		}
	}
	if in.Encoding != "auto" && in.Encoding != "utf-8" && in.Encoding != "cp949" && in.Encoding != "shift_jis" && in.Encoding != "cp1252" {
		return in, m3uInvalid("지원하지 않는 파일 인코딩입니다.")
	}
	if value := v["relative_library_id"]; value != nil {
		id, e := m3uText(value, 1, 100)
		if e == nil {
			id, e = tracksUUID(id)
		}
		if e != nil {
			return in, m3uInvalid("음악 폴더 ID가 올바르지 않습니다.")
		}
		in.Relative = &id
	}
	if value, exists := v["playlist_folder"]; exists {
		in.Folder, e = m3uText(value, 0, 2000)
		if e != nil {
			return in, e
		}
	}
	if value, exists := v["mappings"]; exists {
		if value == nil {
			return in, m3uInvalid("음악 폴더 연결 형식이 올바르지 않습니다.")
		}
		in.Mappings, e = parseM3UMappings(value)
	}
	return in, e
}
func (in m3uDocument) payload() map[string]any {
	mappings := make([]any, len(in.Mappings))
	for i, m := range in.Mappings {
		mappings[i] = map[string]any{"library_id": m.Library, "root": m.Root}
	}
	var relative any
	if in.Relative != nil {
		relative = *in.Relative
	}
	return map[string]any{"content_base64": in.Content, "encoding": in.Encoding, "playlist_folder": in.Folder, "relative_library_id": relative, "mappings": mappings}
}

var m3uDrive = regexp.MustCompile(`^[A-Za-z]:/`)
var m3uScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

func m3uControls(value string) bool {
	return strings.ContainsFunc(value, func(r rune) bool { return r < 32 || r == 127 })
}

// Paths are document values. Never use filepath, os.Open, or HTTP on this input.
func cleanM3UPath(value, folder string) (string, bool, bool, error) {
	fail := func(reason string) (string, bool, bool, error) { return "", false, false, errors.New(reason) }
	if m3uControls(value) {
		return fail("invalid")
	}
	if strings.HasPrefix(strings.ToLower(value), "file:") {
		u, e := url.Parse(value)
		if e != nil || u.RawQuery != "" || u.Fragment != "" || u.User != nil || u.Port() != "" {
			return fail("invalid")
		}
		value = u.Path
		if u.Opaque != "" {
			value = u.Opaque
		}
		if !utf8.ValidString(value) || m3uControls(value) {
			return fail("invalid")
		}
		host := strings.ToLower(u.Hostname())
		if host != "" && host != "localhost" {
			value = "//" + host + value
		}
		if strings.HasPrefix(value, "/") && m3uDrive.MatchString(value[1:]) {
			value = value[1:]
		}
	}
	value = strings.ReplaceAll(value, `\`, "/")
	if strings.HasPrefix(value, "//?/") || strings.HasPrefix(value, "//./") {
		return fail("unsupported")
	}
	windows := m3uDrive.MatchString(value) || strings.HasPrefix(value, "//")
	anchor, tail := "", value
	switch {
	case m3uDrive.MatchString(value):
		anchor, tail = value[:3], value[3:]
	case strings.HasPrefix(value, "//"):
		pieces := strings.Split(value[2:], "/")
		if len(pieces) < 2 || pieces[0] == "" || pieces[1] == "" || pieces[0] == "." || pieces[0] == ".." || pieces[1] == "." || pieces[1] == ".." {
			return fail("invalid")
		}
		anchor = "//" + pieces[0] + "/" + pieces[1] + "/"
		tail = strings.Join(pieces[2:], "/")
	case strings.HasPrefix(value, "/"):
		anchor, tail = "/", value[1:]
	default:
		if m3uScheme.MatchString(value) {
			return fail("unsupported")
		}
		if folder != "" {
			tail = folder + "/" + value
		}
	}
	parts := []string{}
	for _, part := range strings.Split(tail, "/") {
		switch part {
		case "", ".":
		case "..":
			if len(parts) == 0 {
				return fail("outside_root")
			}
			parts = parts[:len(parts)-1]
		default:
			parts = append(parts, part)
		}
	}
	return norm.NFC.String(anchor + strings.Join(parts, "/")), anchor != "", windows, nil
}
func m3uTruncate(value string, limit int) string {
	r := []rune(value)
	if len(r) > limit {
		return string(r[:limit])
	}
	return value
}
func decodeDocumentText(raw []byte, requested string) (string, string, error) {
	invalid := errors.New("invalid document encoding")
	encoding := requested
	if encoding == "auto" {
		encoding = "utf-8-sig"
		if bytes.HasPrefix(raw, []byte{255, 254}) || bytes.HasPrefix(raw, []byte{254, 255}) {
			encoding = "utf-16"
		}
	} else if encoding == "utf-8" {
		encoding = "utf-8-sig"
	}
	var text string
	switch encoding {
	case "utf-8-sig":
		raw = bytes.TrimPrefix(raw, []byte{239, 187, 191})
		if !utf8.Valid(raw) {
			return "", "", invalid
		}
		text = string(raw)
	case "utf-16":
		if len(raw) < 2 || len(raw)%2 != 0 || !(bytes.HasPrefix(raw, []byte{255, 254}) || bytes.HasPrefix(raw, []byte{254, 255})) {
			return "", "", invalid
		}
		little := raw[0] == 255
		units := make([]uint16, (len(raw)-2)/2)
		for i := range units {
			if little {
				units[i] = binary.LittleEndian.Uint16(raw[2+i*2:])
			} else {
				units[i] = binary.BigEndian.Uint16(raw[2+i*2:])
			}
		}
		for i := 0; i < len(units); i++ {
			u := units[i]
			if u >= 0xdc00 && u <= 0xdfff {
				return "", "", invalid
			}
			if u >= 0xd800 && u <= 0xdbff {
				i++
				if i >= len(units) || units[i] < 0xdc00 || units[i] > 0xdfff {
					return "", "", invalid
				}
			}
		}
		text = string(utf16.Decode(units))
	case "cp949":
		decoded, e := korean.EUCKR.NewDecoder().Bytes(raw)
		if e != nil || bytes.Contains(decoded, []byte("�")) {
			return "", "", invalid
		}
		text = string(decoded)
	case "shift_jis":
		// x/text also accepts Windows-31J extensions. The input contract is JIS.
		for i := 0; i < len(raw); i++ {
			b := raw[i]
			if b < 128 || b >= 0xa1 && b <= 0xdf {
				continue
			}
			if !(b >= 0x81 && b <= 0x9f || b >= 0xe0 && b <= 0xea) || i+1 >= len(raw) {
				return "", "", invalid
			}
			i++
			b2 := raw[i]
			if !(b2 >= 0x40 && b2 <= 0x7e || b2 >= 0x80 && b2 <= 0xfc) || b == 0xea && b2 > 0xa4 {
				return "", "", invalid
			}
		}
		decoded, e := japanese.ShiftJIS.NewDecoder().Bytes(raw)
		if e != nil || bytes.Contains(decoded, []byte("�")) {
			return "", "", invalid
		}
		text = strings.NewReplacer("～", "〜", "∥", "‖", "－", "−", "￠", "¢", "￡", "£", "￢", "¬").Replace(string(decoded))
	case "cp1252":
		decoded, e := charmap.Windows1252.NewDecoder().Bytes(raw)
		if e != nil || bytes.Contains(decoded, []byte("�")) {
			return "", "", invalid
		}
		text = string(decoded)
	default:
		return "", "", invalid
	}
	return text, encoding, nil
}
func parseM3UText(in m3uDocument) (string, string, []any, error) {
	invalid := m3uInvalid("파일을 해석할 수 없습니다. 인코딩을 선택하거나 M3U8로 다시 저장하세요.")
	// Go's base64 decoder ignores line breaks; Python validate=True rejects them.
	if strings.ContainsAny(in.Content, "\r\n") {
		return "", "", nil, invalid
	}
	raw, e := base64.StdEncoding.DecodeString(in.Content)
	if e != nil {
		return "", "", nil, invalid
	}
	if len(raw) > m3uMaxBytes {
		return "", "", nil, &coreHTTPError{413, "M3U 파일은 2MiB까지 지원합니다."}
	}
	text, encoding, e := decodeDocumentText(raw, in.Encoding)
	if e != nil {
		return "", "", nil, invalid
	}
	if strings.ContainsRune(text, 0) {
		return "", "", nil, m3uInvalid("텍스트 재생목록이 아닙니다. 인코딩을 확인하세요.")
	}
	rows := []any{}
	name, label := "", ""
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	for index, line := range strings.Split(text, "\n") {
		line = documentStrip(line)
		upper := strings.ToUpper(line)
		switch {
		case line == "":
		case strings.HasPrefix(upper, "#EXT-X-"):
			return "", "", nil, m3uInvalid("HLS 스트리밍 목록은 가져올 수 없습니다. 음악 파일 목록을 사용하세요.")
		case strings.HasPrefix(upper, "#PLAYLIST:"):
			name = m3uTruncate(documentStrip(line[len("#PLAYLIST:"):]), 200)
		case strings.HasPrefix(upper, "#EXTINF:"):
			_, label, _ = strings.Cut(line, ",")
			label = m3uTruncate(label, 300)
		case !strings.HasPrefix(line, "#"):
			if utf8.RuneCountInString(line) > 4000 || len(rows) >= 5000 {
				return "", "", nil, m3uInvalid("목록은 최대 5,000항목이며 한 경로는 4,000자까지 지원합니다.")
			}
			rows = append(rows, map[string]any{"line": int64(index + 1), "source": line, "label": label})
			label = ""
		}
	}
	if len(rows) == 0 {
		return "", "", nil, m3uInvalid("목록에 음악 파일 경로가 없습니다.")
	}
	return name, encoding, rows, nil
}
func m3uHash(value any) (string, error) {
	raw, e := pythonCompactJSON(value)
	if e != nil {
		return "", e
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), nil
}

func previewM3U(ctx context.Context, tx pgx.Tx, actor principal, in m3uDocument) (map[string]any, error) {
	name, encoding, rows, e := parseM3UText(in)
	if e != nil {
		return nil, e
	}
	libraries := map[string]bool{}
	for _, m := range in.Mappings {
		libraries[m.Library] = true
	}
	if in.Relative != nil {
		libraries[*in.Relative] = true
	}
	allowed := map[string]bool{}
	for _, id := range actor.Libraries {
		allowed[id] = true
	}
	if len(libraries) == 0 {
		return nil, &coreHTTPError{403, "접근할 수 있는 음악 폴더를 선택하세요."}
	}
	ids := []string{}
	for id := range libraries {
		if !allowed[id] {
			return nil, &coreHTTPError{403, "접근할 수 있는 음악 폴더를 선택하세요."}
		}
		ids = append(ids, id)
	}
	folder, absolute, _, e := cleanM3UPath(in.Folder, "")
	invalid := m3uInvalid("원본 음악 폴더는 절대 경로, 목록 위치는 음악 폴더 안의 상대 경로로 입력하세요.")
	if e != nil || absolute {
		return nil, invalid
	}
	type mapping struct {
		parts   []string
		library string
		windows bool
	}
	mappings := []mapping{}
	for _, m := range in.Mappings {
		root, absolute, windows, e := cleanM3UPath(m.Root, "")
		if e != nil || !absolute {
			return nil, invalid
		}
		mappings = append(mappings, mapping{strings.Split(strings.TrimRight(root, "/"), "/"), m.Library, windows})
	}
	type target struct{ library, path string }
	exact, folded := map[target][]map[string]any{}, map[target][]map[string]any{}
	query, e := tx.Query(ctx, `SELECT a.id,a.library_id,a.relative_path,a.status,l.status FROM file_assets a JOIN libraries l ON l.id=a.library_id WHERE a.library_id=ANY($1::varchar[])`, ids)
	if e != nil {
		return nil, e
	}
	fold := cases.Fold()
	for query.Next() {
		var id, lib, path, status, libraryStatus string
		if e = query.Scan(&id, &lib, &path, &status, &libraryStatus); e != nil {
			query.Close()
			return nil, e
		}
		value := map[string]any{"id": id, "library_id": lib, "path": path, "available": status == "available" && libraryStatus != "unavailable" && libraryStatus != "not_scanned"}
		normalized := norm.NFC.String(strings.ReplaceAll(path, `\`, "/"))
		key := target{lib, normalized}
		exact[key] = append(exact[key], value)
		key.path = fold.String(normalized)
		folded[key] = append(folded[key], value)
	}
	e = query.Err()
	query.Close()
	if e != nil {
		return nil, e
	}
	type resolved struct {
		values            []any
		count             int64
		signature, method string
	}
	memo := map[string]resolved{}
	selected := map[string]bool{}
	results := []any{}
	for _, row := range rows {
		result := row.(map[string]any)
		result["status"] = "missing"
		result["match"] = nil
		result["candidates"] = []any{}
		path, absolute, _, e := cleanM3UPath(result["source"].(string), folder)
		if e != nil {
			reason := e.Error()
			if reason != "unsupported" && reason != "outside_root" {
				reason = "invalid"
			}
			result["status"] = reason
			results = append(results, result)
			continue
		}
		targets := []target{}
		if absolute {
			parts := strings.Split(path, "/")
			longest := 0
			for _, m := range mappings {
				if len(parts) <= len(m.parts) {
					continue
				}
				matches := true
				for i, prefix := range m.parts {
					left := parts[i]
					if m.windows {
						left, prefix = fold.String(left), fold.String(prefix)
					}
					if left != prefix {
						matches = false
						break
					}
				}
				if !matches || len(m.parts) < longest {
					continue
				}
				if len(m.parts) > longest {
					longest = len(m.parts)
					targets = nil
				}
				targets = append(targets, target{m.library, strings.Join(parts[len(m.parts):], "/")})
			}
		} else if in.Relative != nil {
			targets = append(targets, target{*in.Relative, path})
		}
		if len(targets) == 0 {
			result["status"] = "unmapped_root"
		}
		keyValues := make([][2]string, len(targets))
		for i, t := range targets {
			keyValues[i] = [2]string{t.library, t.path}
		}
		keyBytes, _ := json.Marshal(keyValues)
		key := string(keyBytes)
		cached, ok := memo[key]
		if !ok {
			candidate := map[string]map[string]any{}
			for _, t := range targets {
				for _, v := range exact[t] {
					candidate[v["id"].(string)] = v
				}
			}
			method := "exact"
			if len(candidate) == 0 {
				method = "case_insensitive"
				for _, t := range targets {
					t.path = fold.String(t.path)
					for _, v := range folded[t] {
						candidate[v["id"].(string)] = v
					}
				}
			}
			ordered := []string{}
			for id := range candidate {
				ordered = append(ordered, id)
			}
			sort.Strings(ordered)
			values := make([]any, len(ordered))
			for i, id := range ordered {
				values[i] = candidate[id]
			}
			signature, e := m3uHash(values)
			if e != nil {
				return nil, e
			}
			cached = resolved{values, int64(len(values)), signature, method}
			if len(cached.values) > 20 {
				cached.values = cached.values[:20]
			}
			memo[key] = cached
		}
		if cached.count > 0 {
			result["candidates"] = cached.values
			result["candidate_count"] = cached.count
			result["candidate_revision"] = cached.signature
			result["match"] = cached.method
			status := "ambiguous"
			if cached.count == 1 {
				status = "unavailable"
				if cached.values[0].(map[string]any)["available"] == true {
					status = "matched"
				}
			}
			result["status"] = status
			for _, v := range cached.values {
				selected[v.(map[string]any)["id"].(string)] = true
			}
		}
		results = append(results, result)
	}
	revision, e := m3uHash(map[string]any{"user": actor.User, "document": in.payload(), "results": results})
	if e != nil {
		return nil, e
	}
	titles := map[string]string{}
	selectedIDs := []string{}
	for id := range selected {
		selectedIDs = append(selectedIDs, id)
	}
	if len(selectedIDs) > 0 {
		query, e = tx.Query(ctx, `SELECT id,tags FROM file_assets WHERE id=ANY($1::varchar[])`, selectedIDs)
		if e != nil {
			return nil, e
		}
		for query.Next() {
			var id string
			var raw json.RawMessage
			if e = query.Scan(&id, &raw); e != nil {
				query.Close()
				return nil, e
			}
			tags := map[string]any{}
			if e = tracksDecode(raw, &tags); e != nil {
				query.Close()
				return nil, e
			}
			if tracksTruth(tags["title"]) {
				titles[id] = m3uTruncate(sourcePlaylistText(tags["title"], "", 500), 500)
			}
		}
		e = query.Err()
		query.Close()
		if e != nil {
			return nil, e
		}
	}
	assets := map[string]any{}
	matched, unavailable := int64(0), int64(0)
	for _, v := range results {
		row := v.(map[string]any)
		if _, ok := row["candidate_count"]; !ok {
			row["candidate_count"] = int64(0)
		}
		delete(row, "candidate_revision")
		candidateIDs := []any{}
		for _, c := range row["candidates"].([]any) {
			candidate := c.(map[string]any)
			id := candidate["id"].(string)
			candidateIDs = append(candidateIDs, id)
			copy := map[string]any{}
			for k, v := range candidate {
				copy[k] = v
			}
			copy["title"] = titles[id]
			assets[id] = copy
		}
		row["candidates"] = candidateIDs
		if row["status"] == "matched" {
			matched++
		}
		if row["status"] == "unavailable" {
			unavailable++
		}
	}
	return map[string]any{"name": name, "encoding": encoding, "revision": revision, "items": results, "assets": assets, "total": int64(len(results)), "matched": matched, "unavailable": unavailable}, nil
}

func parseM3UImport(raw []byte) (m3uImport, error) {
	var in m3uImport
	v, e := m3uFields(raw, "document", "preview_revision", "choices", "skipped_confirmed", "playlist_id", "operation_id", "user_id", "name")
	if e != nil {
		return in, e
	}
	document, e := json.Marshal(v["document"])
	if e == nil {
		in.Document, e = parseM3UDocument(document)
	}
	if e != nil {
		return in, e
	}
	in.Revision, e = m3uText(v["preview_revision"], 64, 64)
	if e != nil {
		return in, e
	}
	if _, e = hex.DecodeString(in.Revision); e != nil || in.Revision != strings.ToLower(in.Revision) {
		return in, m3uInvalid("미리보기 확인값이 올바르지 않습니다.")
	}
	id, e := m3uText(v["playlist_id"], 1, 100)
	if e == nil {
		in.Playlist, e = tracksUUID(id)
	}
	if e != nil {
		return in, m3uInvalid("재생목록 ID가 올바르지 않습니다.")
	}
	if skip, exists := v["skipped_confirmed"]; exists {
		in.Skipped, e = tracksBool(skip)
		if e != nil {
			return in, m3uInvalid("제외 항목을 확인하세요.")
		}
	}
	choices, ok := v["choices"].([]any)
	if !ok || len(choices) < 1 || len(choices) > 5000 {
		return in, m3uInvalid("목록은 1~5,000항목을 지원합니다.")
	}
	entries := []any{}
	for i, choice := range choices {
		if choice == nil {
			if !in.Skipped {
				return in, m3uInvalid("선택하지 않은 항목을 제외할지 확인하세요.")
			}
			continue
		}
		id, e := m3uText(choice, 1, 100)
		if e == nil {
			id, e = tracksUUID(id)
		}
		if e != nil {
			return in, m3uInvalid("곡 ID가 올바르지 않습니다.")
		}
		choices[i] = id
		entries = append(entries, id)
	}
	if len(entries) == 0 {
		return in, m3uInvalid("가져올 곡을 한 곡 이상 선택하세요.")
	}
	in.Choices = choices
	change, _ := json.Marshal(map[string]any{"operation_id": v["operation_id"], "user_id": v["user_id"], "name": v["name"], "expected_version": 0, "entries": entries})
	in.Change, e = parseOfflinePlaylistInput(change)
	if e != nil {
		return in, m3uInvalid("가져올 목록 형식이 올바르지 않습니다.")
	}
	return in, nil
}

func exportM3U(ctx context.Context, tx pgx.Tx, actor principal, id string, version *big.Int, mappings []m3uMapping) (map[string]any, error) {
	item, e := ownedPlaylist(ctx, tx, actor.User, id)
	if e != nil {
		return nil, e
	}
	if !version.IsInt64() || item.Version != version.Int64() {
		return nil, &coreHTTPError{409, "목록이 변경됐습니다. 새로고침한 뒤 내보내세요."}
	}
	page, e := playlistItems(ctx, tx, actor, item)
	if e != nil {
		return nil, e
	}
	tracks := page.(map[string]any)["items"].([]tracksItem)
	roots := map[string]string{}
	allowed := map[string]bool{}
	for _, id := range actor.Libraries {
		allowed[id] = true
	}
	for _, m := range mappings {
		path, absolute, _, e := cleanM3UPath(m.Root, "")
		_, exists := roots[m.Library]
		if e != nil || !absolute || exists {
			return nil, m3uInvalid("라이브러리마다 플레이어에서 사용하는 절대 폴더 경로 하나를 입력하세요.")
		}
		if !allowed[m.Library] {
			return nil, &coreHTTPError{403, "접근할 수 없는 음악 폴더가 있습니다."}
		}
		roots[m.Library] = strings.TrimRight(path, "/")
	}
	used := map[string]bool{}
	for _, track := range tracks {
		used[track.LibraryID] = true
	}
	if len(roots) == 0 && len(used) > 1 {
		return nil, m3uInvalid("여러 라이브러리의 목록은 각 음악 폴더의 플레이어 경로를 입력해야 합니다.")
	}
	if len(roots) > 0 {
		for id := range used {
			if _, ok := roots[id]; !ok {
				return nil, m3uInvalid("여러 라이브러리의 목록은 각 음악 폴더의 플레이어 경로를 입력해야 합니다.")
			}
		}
	}
	singleLine := func(v string) string {
		return documentStrip(strings.Map(func(r rune) rune {
			if r < 32 || r == 127 {
				return ' '
			}
			return r
		}, v))
	}
	lines := []string{"#EXTM3U", "#PLAYLIST:" + singleLine(item.Name)}
	unavailable := int64(0)
	for _, track := range tracks {
		if track.Path != documentStrip(track.Path) || m3uControls(track.Path) {
			return nil, m3uInvalid("M3U 경로로 안전하게 표현할 수 없는 파일 이름이 있습니다.")
		}
		path := "./" + track.Path
		if len(roots) > 0 {
			path = roots[track.LibraryID] + "/" + track.Path
		}
		artist := ""
		if list, ok := track.Metadata["artist"].([]any); ok {
			names := []string{}
			for _, v := range list {
				n, ok := v.(string)
				if !ok {
					return nil, m3uInvalid("가수 정보가 올바르지 않습니다.")
				}
				names = append(names, n)
			}
			artist = strings.Join(names, " · ")
		} else if tracksTruth(track.Metadata["artist"]) {
			artist = sourcePlaylistText(track.Metadata["artist"], "", 2000)
		}
		title := sourcePlaylistText(track.Metadata["title"], track.Path, 10000)
		if !tracksTruth(track.Metadata["title"]) {
			title = track.Path
		}
		if artist != "" {
			title = artist + " - " + title
		}
		duration := int64(-1)
		switch v := track.Metadata["duration"].(type) {
		case json.Number:
			f, e := v.Float64()
			if e == nil && f > 0 && f < 1<<63 {
				duration = int64(f)
			}
		case bool:
			if v {
				duration = 1
			}
		}
		lines = append(lines, "#EXTINF:"+strconv.FormatInt(duration, 10)+","+singleLine(title), path)
		if !track.Available {
			unavailable++
		}
	}
	filename := strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, item.Name)
	filename = m3uTruncate(strings.Trim(filename, ". "), 180)
	if filename == "" {
		filename = "playlist"
	}
	text := strings.Join(lines, "\r\n") + "\r\n"
	if len(text) > m3uMaxBytes {
		return nil, &coreHTTPError{413, "내보내기 결과가 2MiB를 넘습니다. 목록을 나누세요."}
	}
	return map[string]any{"filename": filename + ".m3u8", "text": text, "version": item.Version, "total": len(tracks), "kind": item.Kind, "unavailable": unavailable}, nil
}

func (s *server) servePlaylistFiles(w http.ResponseWriter, r *http.Request) bool {
	action, id := "", ""
	switch r.URL.Path {
	case "/api/playlist-files/preview":
		action = "preview"
	case "/api/playlist-files/import":
		action = "import"
	default:
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if len(parts) == 4 && parts[0] == "api" && parts[1] == "playlists" && parts[3] == "export-m3u" {
			action, id = "export", parts[2]
		}
	}
	if action == "" {
		return false
	}
	if r.Method != http.MethodPost {
		return s.rejectCoreMethod(w, r, "POST")
	}
	raw, ok := readCoreJSONBodyLimit(r, 4*m3uMaxBytes)
	if !ok {
		return s.rejectCoreValidationLimit(w, r, raw, false, 4*m3uMaxBytes)
	}
	var document m3uDocument
	var imported m3uImport
	var version *big.Int
	var mappings []m3uMapping
	var e error
	switch action {
	case "preview":
		document, e = parseM3UDocument(raw)
	case "import":
		imported, e = parseM3UImport(raw)
	case "export":
		id, e = tracksUUID(id)
		if e == nil {
			var v map[string]any
			v, e = m3uFields(raw, "expected_version", "roots")
			if e == nil {
				version, e = playlistInteger(v["expected_version"])
				if e == nil && version.Sign() < 1 {
					e = m3uInvalid("목록 버전이 올바르지 않습니다.")
				}
				if e == nil {
					if value, exists := v["roots"]; exists && value == nil {
						e = m3uInvalid("음악 폴더 연결 형식이 올바르지 않습니다.")
					} else {
						mappings, e = parseM3UMappings(v["roots"])
					}
				}
			}
		}
	}
	if e != nil {
		return s.rejectCoreValidationLimit(w, r, raw, false, 4*m3uMaxBytes)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	if action == "import" {
		options = pgx.TxOptions{IsoLevel: pgx.ReadCommitted}
	}
	tx, e := s.pool.BeginTx(ctx, options)
	var result any
	if e == nil {
		defer tx.Rollback(ctx)
		var actor principal
		actor, e = s.authenticate(ctx, tx, r.Header.Get("Authorization"))
		if e == nil {
			switch action {
			case "preview":
				result, e = previewM3U(ctx, tx, actor, document)
			case "export":
				result, e = exportM3U(ctx, tx, actor, id, version, mappings)
			case "import":
				var old map[string]any
				old, _, e = sourcePlaylistReceipt(ctx, tx, actor.User, imported.Change.Operation)
				if e == nil && old == nil {
					var preview map[string]any
					preview, e = previewM3U(ctx, tx, actor, imported.Document)
					if e == nil && (preview["revision"] != imported.Revision || len(preview["items"].([]any)) != len(imported.Choices)) {
						e = &coreHTTPError{409, "경로 연결 결과가 변경됐습니다. 다시 미리 보세요."}
					}
				}
				if e == nil {
					result, e = commitOfflinePlaylist(ctx, tx, actor, imported.Playlist, imported.Change)
				}
			}
		}
		if e == nil {
			e = documentWriteError(tx.Commit(ctx))
		}
	}
	if e != nil {
		writeCoreFailure(w, r, e, "재생목록 파일을 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
