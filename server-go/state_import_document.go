package main

import (
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/cases"
)

const stateImportMaxBytes = 16 << 20
const stateImportMaxRows = 50000

type stateImportInput struct {
	Library, Root, Content, Source, Encoding, Delimiter, DateFormat string
	URL, Username, Password                                         string
	Auto, Configured                                                bool
	RatingScale, Offset                                             int
}

func stateImportInvalid(message string) error { return &coreHTTPError{422, message} }
func stateImportText(value any) string {
	if value == nil {
		return "None"
	}
	if b, ok := value.(bool); ok {
		if b {
			return "True"
		}
		return "False"
	}
	if s, ok := value.(string); ok {
		return s
	}
	if date, ok := value.(time.Time); ok {
		return date.Format("2006-01-02 15:04:05")
	}
	return subsonicValue(value)
}
func parseStateImportInput(raw []byte, provider string) (stateImportInput, error) {
	in := stateImportInput{Source: "MusicBee", Encoding: "auto", Delimiter: "auto", RatingScale: 5, DateFormat: "dmy", Offset: 540}
	allowed := []string{"library_id", "source_root"}
	if provider == "musicbee" {
		allowed = append(allowed, "auto_match", "content_base64", "source_name", "encoding", "delimiter", "rating_scale", "date_format", "utc_offset_minutes")
	} else {
		allowed = append(allowed, "configured", "url", "username", "password")
	}
	v, e := m3uFields(raw, allowed...)
	if e != nil {
		return in, stateImportInvalid("가져오기 요청 형식이 올바르지 않습니다.")
	}
	if in.Library, e = playbackUUID(v["library_id"]); e != nil {
		return in, stateImportInvalid("음악 폴더 ID를 확인하세요.")
	}
	stringsFields := []struct {
		key      string
		dest     *string
		min, max int
	}{{"source_root", &in.Root, 0, 2000}}
	if provider == "musicbee" {
		stringsFields = append(stringsFields, struct {
			key      string
			dest     *string
			min, max int
		}{"content_base64", &in.Content, 0, 4 * ((stateImportMaxBytes + 2) / 3)}, struct {
			key      string
			dest     *string
			min, max int
		}{"source_name", &in.Source, 1, 100}, struct {
			key      string
			dest     *string
			min, max int
		}{"encoding", &in.Encoding, 1, 20}, struct {
			key      string
			dest     *string
			min, max int
		}{"delimiter", &in.Delimiter, 1, 20}, struct {
			key      string
			dest     *string
			min, max int
		}{"date_format", &in.DateFormat, 1, 20})
	} else {
		stringsFields = append(stringsFields, struct {
			key      string
			dest     *string
			min, max int
		}{"url", &in.URL, 0, 2000}, struct {
			key      string
			dest     *string
			min, max int
		}{"username", &in.Username, 0, 200}, struct {
			key      string
			dest     *string
			min, max int
		}{"password", &in.Password, 0, 2000})
	}
	for _, f := range stringsFields {
		value, exists := v[f.key]
		if !exists {
			if f.key == "content_base64" {
				return in, stateImportInvalid("파일을 선택하세요.")
			}
			continue
		}
		*f.dest, e = m3uText(value, f.min, f.max)
		if e != nil {
			return in, stateImportInvalid("가져오기 요청 형식이 올바르지 않습니다.")
		}
	}
	for key, dest := range map[string]*bool{"auto_match": &in.Auto, "configured": &in.Configured} {
		if value, exists := v[key]; exists {
			var ok bool
			*dest, ok = value.(bool)
			if !ok {
				return in, stateImportInvalid("가져오기 선택값을 확인하세요.")
			}
		}
	}
	if value, exists := v["rating_scale"]; exists {
		if playbackIntegerEqual(value, 5) {
			in.RatingScale = 5
		} else if playbackIntegerEqual(value, 100) {
			in.RatingScale = 100
		} else {
			return in, stateImportInvalid("별점 척도를 확인하세요.")
		}
	}
	if value, exists := v["utc_offset_minutes"]; exists {
		n, ok := value.(json.Number)
		if !ok {
			return in, stateImportInvalid("시간대를 확인하세요.")
		}
		number, e := n.Int64()
		if e != nil || number < -720 || number > 840 {
			return in, stateImportInvalid("시간대를 확인하세요.")
		}
		in.Offset = int(number)
	}
	if !strings.Contains("|auto|utf-8|cp949|shift_jis|utf-16|", "|"+in.Encoding+"|") || !strings.Contains("|auto|tab|comma|semicolon|", "|"+in.Delimiter+"|") || !strings.Contains("|ymd|dmy|mdy|", "|"+in.DateFormat+"|") {
		return in, stateImportInvalid("파일 인코딩·구분자·날짜 형식을 확인하세요.")
	}
	return in, nil
}

func stateImportDate(value any, format string, offset int) (time.Time, error) {
	if date, ok := value.(time.Time); ok {
		return date.UTC(), nil
	}
	text := stateImportText(value)
	text = strings.ReplaceAll(text, "Z", "+00:00")
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02T15:04Z07:00", "2006-01-02 15:04Z07:00", "20060102T150405Z07:00"} {
		if d, e := time.Parse(layout, text); e == nil {
			return d.UTC(), nil
		}
	}
	zone := time.FixedZone("import", offset*60)
	patterns := []string{"2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999", "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02", "20060102T150405", "20060102"}
	if format == "dmy" {
		patterns = append(patterns, "02/01/2006 15:04")
	} else if format == "mdy" {
		patterns = append(patterns, "01/02/2006 15:04")
	}
	for _, layout := range patterns {
		if d, e := time.ParseInLocation(layout, text, zone); e == nil {
			return d.UTC(), nil
		}
	}
	return time.Time{}, errors.New("invalid date")
}
func stateImportValues(values map[string]any, scale int, dateFormat string, offset int) (map[string]any, []any) {
	result, issues := map[string]any{}, []any{}
	for _, key := range []string{"favorite", "rating", "count", "last"} {
		value, exists := values[key]
		if !exists {
			continue
		}
		valid := true
		switch key {
		case "favorite":
			token := cases.Fold().String(documentStrip(stateImportText(value)))
			positive := map[string]bool{"1": true, "true": true, "yes": true, "y": true, "♥": true, "❤": true, "♥︎": true, "예": true, "love": true, "loved": true}
			negative := map[string]bool{"": true, "0": true, "false": true, "no": true, "n": true, "아니오": true}
			valid = positive[token] || negative[token]
			if valid {
				result["favorite"] = positive[token]
			}
		case "rating", "count":
			var n float64
			var e error
			if tracksTruth(value) {
				if b, ok := value.(bool); ok {
					if b {
						n = 1
					}
				} else {
					n, e = strconv.ParseFloat(documentStrip(stateImportText(value)), 64)
				}
			}
			valid = e == nil && !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0
			if key == "rating" {
				valid = valid && n <= float64(scale)
				if valid {
					result["rating"] = n * 5 / float64(scale)
				}
			} else {
				valid = valid && n == math.Trunc(n) && n <= 2147483647
				if valid {
					result["imported_play_count"] = int64(n)
				}
			}
		case "last":
			if tracksTruth(value) {
				d, e := stateImportDate(value, dateFormat, offset)
				valid = e == nil && !d.After(time.Now().UTC().Add(5*time.Minute))
				if valid {
					result["imported_last_played"] = subsonicPythonStamp(d)
				}
			}
		}
		if !valid {
			label := map[string]string{"favorite": "좋아요", "rating": "별점", "count": "재생 횟수", "last": "최근 재생 시각"}[key]
			issues = append(issues, label+" 형식 오류")
		}
	}
	return result, issues
}

var stateImportAliases = map[string][]string{
	"path": {"Location", "File Path", "파일 경로", "경로", "Path"}, "folder": {"Folder", "폴더"}, "filename": {"Filename", "File Name", "파일 이름"}, "title": {"Name", "Title", "제목", "곡 이름"}, "favorite": {"Love", "Loved", "Favorite", "Favourite", "좋아요", "사랑함"}, "rating": {"Rating", "평점", "별점"}, "count": {"Play Count", "PlayCount", "재생 횟수"}, "last": {"Play Date UTC", "Last Played", "마지막 재생", "최근 재생"},
}

func stateImportHeader(s string) string {
	return cases.Fold().String(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || strings.ContainsRune("_<>-", r) {
			return -1
		}
		return r
	}, s))
}

var stateImportEntities = regexp.MustCompile(`(?is)<!ENTITY|<!DOCTYPE[^>]*\[`)
var stateImportXMLDeclaration = regexp.MustCompile(`(?s)^\s*<\?xml[^?]*\?>`)

// Standard XML decoding performs no external entity/file/network resolution.
// Depth and element budgets bound adversarial plist documents in memory.
func stateImportPlistNode(d *xml.Decoder, start xml.StartElement, depth int) (any, error) {
	if depth > 64 {
		return nil, errors.New("plist too deep")
	}
	name := start.Name.Local
	if name == "dict" || name == "array" || name == "plist" {
		dict := map[string]any{}
		list := []any{}
		key := ""
		hasKey := false
		for {
			token, e := d.Token()
			if e != nil {
				return nil, e
			}
			switch t := token.(type) {
			case xml.StartElement:
				v, e := stateImportPlistNode(d, t, depth+1)
				if e != nil {
					return nil, e
				}
				if name == "dict" {
					if t.Name.Local == "key" {
						if hasKey {
							return nil, errors.New("duplicate plist key")
						}
						key, hasKey = v.(string), true
					} else {
						if !hasKey {
							return nil, errors.New("missing plist key")
						}
						dict[key] = v
						hasKey = false
					}
				} else {
					list = append(list, v)
				}
			case xml.EndElement:
				if t.Name == start.Name {
					if name == "dict" {
						if hasKey {
							return nil, errors.New("missing plist value")
						}
						return dict, nil
					}
					if name == "plist" {
						if len(list) != 1 {
							return nil, errors.New("plist root")
						}
						return list[0], nil
					}
					return list, nil
				}
			}
		}
	}
	var text string
	if e := d.DecodeElement(&text, &start); e != nil {
		return nil, e
	}
	switch name {
	case "key", "string":
		return text, nil
	case "integer":
		token, base := documentStrip(text), 10
		if strings.HasPrefix(token, "0x") {
			token, base = token[2:], 16
		}
		integer, ok := new(big.Int).SetString(token, base)
		if !ok {
			return nil, errors.New("invalid plist integer")
		}
		return json.Number(integer.String()), nil
	case "real":
		n, e := strconv.ParseFloat(documentStrip(text), 64)
		return n, e
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "date":
		d, e := time.Parse(time.RFC3339, documentStrip(text))
		return d.UTC(), e
	case "data":
		return base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), ""))
	}
	return nil, errors.New("invalid plist element")
}
func parseMusicBeeDocument(in stateImportInput) ([]any, []string, string, error) {
	invalid := stateImportInvalid("파일을 읽을 수 없습니다. 크기(16MiB)와 문자 인코딩을 확인하세요.")
	if strings.ContainsAny(in.Content, "\r\n") {
		return nil, nil, "", invalid
	}
	raw, e := base64.StdEncoding.DecodeString(in.Content)
	if e != nil || len(raw) > stateImportMaxBytes {
		return nil, nil, "", invalid
	}
	text, _, e := decodeDocumentText(raw, in.Encoding)
	if e != nil {
		return nil, nil, "", invalid
	}
	if strings.ContainsRune(text, 0) {
		return nil, nil, "", stateImportInvalid("MusicBee에서 내보낸 XML 또는 CSV 파일을 선택하세요. .mbl 파일은 지원하지 않습니다.")
	}
	trim := strings.TrimLeftFunc(text, unicode.IsSpace)
	xmlFile := strings.HasPrefix(trim, "<") && !strings.HasPrefix(trim, "<File") && !strings.HasPrefix(trim, "<파일") && !strings.HasPrefix(trim, "<Folder")
	rawRows := []map[string]any{}
	kind := "CSV"
	if xmlFile {
		kind = "XML"
		if stateImportEntities.MatchString(text) {
			return nil, nil, "", stateImportInvalid("사용자 정의 XML 엔티티는 허용하지 않습니다.")
		}
		text = stateImportXMLDeclaration.ReplaceAllString(text, "")
		d := xml.NewDecoder(strings.NewReader(text))
		var root any
		for {
			token, e := d.Token()
			if e != nil {
				return nil, nil, "", stateImportInvalid("MusicBee의 iTunes 호환 XML 라이브러리 파일이 아닙니다.")
			}
			if start, ok := token.(xml.StartElement); ok {
				if start.Name.Local != "plist" {
					return nil, nil, "", stateImportInvalid("MusicBee의 iTunes 호환 XML 라이브러리 파일이 아닙니다.")
				}
				root, e = stateImportPlistNode(d, start, 0)
				if e != nil {
					return nil, nil, "", stateImportInvalid("MusicBee의 iTunes 호환 XML 라이브러리 파일이 아닙니다.")
				}
				break
			}
		}
		for {
			token, e := d.Token()
			if e == io.EOF {
				break
			}
			if e != nil {
				return nil, nil, "", stateImportInvalid("MusicBee의 iTunes 호환 XML 라이브러리 파일이 아닙니다.")
			}
			switch value := token.(type) {
			case xml.StartElement, xml.EndElement:
				return nil, nil, "", stateImportInvalid("MusicBee의 iTunes 호환 XML 라이브러리 파일이 아닙니다.")
			case xml.CharData:
				if strings.TrimSpace(string(value)) != "" {
					return nil, nil, "", stateImportInvalid("MusicBee의 iTunes 호환 XML 라이브러리 파일이 아닙니다.")
				}
			}
		}
		fields, ok := root.(map[string]any)
		if !ok {
			return nil, nil, "", stateImportInvalid("MusicBee의 iTunes 호환 XML 라이브러리 파일이 아닙니다.")
		}
		tracks, ok := fields["Tracks"].(map[string]any)
		if !ok {
			return nil, nil, "", stateImportInvalid("MusicBee의 iTunes 호환 XML 라이브러리 파일이 아닙니다.")
		}
		// plist dictionaries retain insertion order in Python. Decode the Tracks
		// order separately from XML tokens rather than sorting numeric IDs.
		keys, e := stateImportPlistTrackOrder(text)
		if e != nil {
			return nil, nil, "", stateImportInvalid("곡 정보 형식이 올바르지 않습니다.")
		}
		for _, key := range keys {
			row, ok := tracks[key].(map[string]any)
			if !ok {
				return nil, nil, "", stateImportInvalid("곡 정보 형식이 올바르지 않습니다.")
			}
			rawRows = append(rawRows, row)
		}
	} else {
		comma := rune(',')
		switch in.Delimiter {
		case "tab":
			comma = '\t'
		case "semicolon":
			comma = ';'
		case "auto":
			comma, e = stateImportCSVDelimiter(text)
			if e != nil {
				return nil, nil, "", stateImportInvalid("CSV 구분자를 선택하거나 XML로 다시 내보내세요.")
			}
		}
		reader := csv.NewReader(strings.NewReader(text))
		reader.Comma = comma
		reader.FieldsPerRecord = -1
		headers, e := reader.Read()
		if e != nil {
			return nil, nil, "", stateImportInvalid("파일에는 1~50,000곡이 있어야 합니다.")
		}
		for {
			fields, e := reader.Read()
			if e == io.EOF {
				break
			}
			if e != nil {
				return nil, nil, "", stateImportInvalid("CSV 구분자를 선택하거나 XML로 다시 내보내세요.")
			}
			if len(fields) > len(headers) {
				return nil, nil, "", stateImportInvalid("CSV 열 수가 맞지 않습니다. 구분자를 확인하세요.")
			}
			if len(rawRows) >= stateImportMaxRows {
				return nil, nil, "", stateImportInvalid("한 번에 50,000곡까지 가져올 수 있습니다.")
			}
			row := map[string]any{}
			for i, key := range headers {
				var value any
				if i < len(fields) {
					value = fields[i]
				}
				row[key] = value
			}
			rawRows = append(rawRows, row)
		}
	}
	if len(rawRows) == 0 || len(rawRows) > stateImportMaxRows {
		return nil, nil, "", stateImportInvalid("파일에는 1~50,000곡이 있어야 합니다.")
	}
	aliases := map[string]string{}
	for key, names := range stateImportAliases {
		for _, name := range names {
			aliases[stateImportHeader(name)] = key
		}
	}
	rows, found := []any{}, map[string]bool{}
	for i, row := range rawRows {
		values := map[string]any{}
		for name, v := range row {
			key := aliases[stateImportHeader(name)]
			if key == "" {
				continue
			}
			if _, exists := values[key]; exists {
				return nil, nil, "", stateImportInvalid("같은 의미의 열이 중복되어 있습니다: " + key)
			}
			values[key] = v
			if key == "favorite" || key == "rating" || key == "count" || key == "last" {
				found[key] = true
			}
		}
		path := ""
		if tracksTruth(values["path"]) {
			path = stateImportText(values["path"])
		}
		if path == "" && tracksTruth(values["folder"]) && tracksTruth(values["filename"]) {
			path = strings.TrimRight(stateImportText(values["folder"]), "/\\") + "/" + stateImportText(values["filename"])
		}
		scale := in.RatingScale
		if xmlFile {
			scale = 100
		}
		state, issues := stateImportValues(values, scale, in.DateFormat, in.Offset)
		if path == "" || len([]rune(path)) > 4000 {
			issues = append(issues, "파일 경로 없음 또는 너무 긴 경로")
		}
		title := ""
		if tracksTruth(values["title"]) {
			title = stateImportText(values["title"])
		}
		rows = append(rows, map[string]any{"row": int64(i + 1), "path": m3uTruncate(path, 4000), "title": m3uTruncate(title, 500), "values": state, "errors": issues})
	}
	if len(found) == 0 {
		return nil, nil, "", stateImportInvalid("좋아요·평점·재생 횟수·최근 재생 열이 없습니다. 내보내기 항목을 확인하세요.")
	}
	fields := []string{}
	for key := range found {
		fields = append(fields, key)
	}
	sort.Strings(fields)
	return rows, fields, kind, nil
}
func stateImportCSVDelimiter(text string) (rune, error) {
	if len(text) > 65536 {
		text = text[:65536]
	}
	best := rune(0)
	score := 0
	for _, comma := range []rune{',', '\t', ';'} {
		r := csv.NewReader(strings.NewReader(text))
		r.Comma = comma
		r.FieldsPerRecord = -1
		counts := map[int]int{}
		for i := 0; i < 20; i++ {
			fields, e := r.Read()
			if e != nil {
				break
			}
			if len(fields) > 1 {
				counts[len(fields)]++
			}
		}
		for _, n := range counts {
			if n > score {
				score, best = n, comma
			}
		}
	}
	if best == 0 {
		return 0, errors.New("delimiter not found")
	}
	return best, nil
}
func stateImportPlistTrackOrder(text string) ([]string, error) {
	d := xml.NewDecoder(bytes.NewBufferString(text))
	depth, tracksDepth := 0, -1
	expect := false
	ids := []string{}
	seen := map[string]bool{}
	for {
		tok, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "key" {
				var key string
				if e = d.DecodeElement(&key, &t); e != nil {
					return nil, e
				}
				if tracksDepth >= 0 && depth == tracksDepth+1 {
					if !seen[key] {
						ids = append(ids, key)
						seen[key] = true
					}
				} else if key == "Tracks" && depth == 3 {
					expect = true
				}
				depth--
			} else if expect {
				if t.Name.Local != "dict" {
					return nil, errors.New("invalid Tracks")
				}
				tracksDepth = depth
				expect = false
			}
		case xml.EndElement:
			if depth == tracksDepth {
				tracksDepth = -1
			}
			depth--
		}
	}
	return ids, nil
}
