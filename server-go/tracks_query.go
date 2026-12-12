package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The public track collection is POST /api/catalog/query. Its pagination is
// offset/limit; neither /api/tracks nor a cursor is part of the Python API.
type tracksQuery struct {
	Query, SortBy, ReleaseID, ArtistID, ArtistName, ArtistRole string
	LibraryIDs, AssetIDs                                       []string
	Rule                                                       *tracksRule
	Descending, IncludeUnavailable                             bool
	Limit, Offset, SelectionLimit                              int64
}

type tracksRule struct {
	Kind, Field, Op string
	Children        []*tracksRule
	Value           any
}

var errTracksForbidden = errors.New("이 라이브러리에 접근할 권한이 없습니다.")
var errTracksReleaseCycle = errors.New("앨범 연결에 순환이 있습니다.")

var tracksFieldTypes = map[string]string{
	"title": "text", "artist": "text", "album": "text", "album_artist": "text",
	"genre": "text", "composer": "text", "label": "text", "codec": "text",
	"year": "number", "duration": "number", "sample_rate": "number", "bit_depth": "number",
	"bpm": "number", "rating": "number", "play_count": "number", "favorite": "boolean",
	"total_play_count": "number", "imported_play_count": "number", "musicbee_play_count": "number", "navidrome_play_count": "number",
	"total_last_played": "date", "imported_last_played": "date", "musicbee_last_played": "date", "navidrome_last_played": "date",
	"added_at": "date", "last_played": "date",
}

func tracksDecode(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}

func parseTracksQuery(raw []byte) (tracksQuery, error) {
	q := tracksQuery{SortBy: "title", Limit: 100, IncludeUnavailable: true}
	var fields map[string]any
	if err := tracksDecode(raw, &fields); err != nil || fields == nil {
		return q, errors.New("invalid catalog query")
	}
	for key, value := range fields {
		switch key {
		case "query", "sort_by", "release_id", "artist_id", "artist_name", "artist_role":
			if value == nil && (key == "release_id" || key == "artist_id" || key == "artist_name") {
				continue
			}
			text, ok := value.(string)
			if !ok || ((key == "query" || key == "artist_name") && utf8.RuneCountInString(text) > 500) {
				return q, fmt.Errorf("invalid %s", key)
			}
			switch key {
			case "query":
				q.Query = text
			case "sort_by":
				q.SortBy = text
			case "release_id":
				q.ReleaseID = text
			case "artist_name":
				q.ArtistName = text
			case "artist_role":
				if !validArtistRole(text) {
					return q, errors.New("invalid artist role")
				}
				q.ArtistRole = text
			case "artist_id":
				var err error
				q.ArtistID, err = tracksUUID(text)
				if err != nil {
					return q, err
				}
			}
		case "library_ids", "asset_ids":
			values, ok := value.([]any)
			maximum := 100
			if key == "asset_ids" {
				maximum = 5000
			}
			if !ok || len(values) > maximum {
				return q, fmt.Errorf("invalid %s", key)
			}
			ids := make([]string, len(values))
			for i, value := range values {
				if ids[i], ok = value.(string); !ok {
					return q, fmt.Errorf("invalid %s item", key)
				}
			}
			if key == "library_ids" {
				q.LibraryIDs = ids
			} else {
				q.AssetIDs = ids
			}
		case "descending", "include_unavailable":
			flag, err := tracksBool(value)
			if err != nil {
				return q, err
			}
			if key == "descending" {
				q.Descending = flag
			} else {
				q.IncludeUnavailable = flag
			}
		case "selection_limit":
			if value == nil {
				continue
			}
			number, ok := value.(json.Number)
			if !ok {
				return q, errors.New("invalid selection_limit")
			}
			bound, err := number.Int64()
			if err != nil || bound < 1 || bound > 5000 {
				return q, errors.New("invalid selection_limit")
			}
			q.SelectionLimit = bound
		case "limit", "offset":
			number, err := tracksInteger(value, true)
			if err != nil || !number.IsInt64() {
				return q, fmt.Errorf("invalid %s", key)
			}
			if key == "limit" {
				q.Limit = number.Int64()
			} else {
				q.Offset = number.Int64()
			}
		case "rule":
			if value != nil {
				nodes := 0
				var err error
				q.Rule, err = tracksParseRule(value, 0, &nodes)
				if err != nil {
					return q, err
				}
			}
		default:
			return q, fmt.Errorf("unknown catalog field %s", key)
		}
	}
	if q.ArtistRole != "" && q.ArtistID == "" {
		return q, errors.New("artist role requires an artist ID")
	}
	if q.Limit < 1 || q.Limit > 5000 || q.Offset < 0 {
		return q, errors.New("invalid catalog pagination")
	}
	switch q.SortBy {
	case "title", "artist", "album", "year", "added_at", "play_count", "total_play_count":
	default:
		return q, errors.New("invalid catalog sort")
	}
	return q, nil
}

func validArtistRole(role string) bool {
	switch role {
	case "primary", "featured", "album", "composer", "lyricist", "remixer", "conductor":
		return true
	default:
		return false
	}
}

func tracksUUID(value string) (string, error) {
	value = strings.TrimPrefix(value, "urn:")
	value = strings.TrimPrefix(value, "uuid:")
	value = strings.Trim(value, "{}")
	value = strings.ReplaceAll(value, "-", "")
	if len(value) != 32 {
		return "", errors.New("invalid artist UUID")
	}
	value = strings.ToLower(value[:8] + "-" + value[8:12] + "-" + value[12:16] + "-" + value[16:20] + "-" + value[20:])
	if !validUUID(value) {
		return "", errors.New("invalid artist UUID")
	}
	return value, nil
}

func tracksBool(value any) (bool, error) {
	if flag, ok := value.(bool); ok {
		return flag, nil
	}
	if number, ok := value.(json.Number); ok {
		value, err := number.Float64()
		if err == nil && (value == 0 || value == 1) {
			return value == 1, nil
		}
	}
	if text, ok := value.(string); ok {
		switch strings.ToLower(text) {
		case "0", "off", "f", "false", "n", "no":
			return false, nil
		case "1", "on", "t", "true", "y", "yes":
			return true, nil
		}
	}
	return false, errors.New("invalid boolean")
}

func tracksInteger(value any, strictFraction bool) (*big.Int, error) {
	if flag, ok := value.(bool); ok {
		if flag {
			return big.NewInt(1), nil
		}
		return big.NewInt(0), nil
	}
	if number, ok := value.(json.Number); ok {
		rational, valid := new(big.Rat).SetString(string(number))
		if valid && (!strictFraction || rational.IsInt()) {
			return new(big.Int).Quo(rational.Num(), rational.Denom()), nil
		}
	}
	if text, ok := value.(string); ok {
		text = strings.TrimSpace(text)
		// Python int and Pydantic allow underscores between decimal digits.
		for i, r := range text {
			if r == '_' && (i == 0 || i+1 == len(text) || text[i-1] < '0' || text[i-1] > '9' || text[i+1] < '0' || text[i+1] > '9') {
				return nil, errors.New("invalid integer")
			}
		}
		if number, valid := new(big.Int).SetString(strings.ReplaceAll(text, "_", ""), 10); valid {
			return number, nil
		}
		if strictFraction {
			if number, valid := new(big.Rat).SetString(text); valid && number.IsInt() && !strings.ContainsAny(text, "eE/") {
				return new(big.Int).Set(number.Num()), nil
			}
		}
	}
	return nil, errors.New("invalid integer")
}

func tracksCustomField(field string) bool {
	if !strings.HasPrefix(field, "user.") {
		return false
	}
	name := strings.TrimPrefix(field, "user.")
	if length := utf8.RuneCountInString(name); length < 1 || length > 64 {
		return false
	}
	for _, r := range name {
		if r != '_' && r != '-' && !unicode.IsLetter(r) && !unicode.IsNumber(r) {
			return false
		}
	}
	return true
}

func tracksParseRule(value any, depth int, nodes *int) (*tracksRule, error) {
	*nodes++
	fields, ok := value.(map[string]any)
	if !ok || depth > 8 || *nodes > 100 {
		return nil, errors.New("invalid rule size")
	}
	rule := &tracksRule{}
	for key, value := range fields {
		switch key {
		case "kind", "field", "op":
			if value == nil && key != "kind" {
				continue
			}
			text, ok := value.(string)
			if !ok {
				return nil, errors.New("invalid rule field")
			}
			switch key {
			case "kind":
				rule.Kind = text
			case "field":
				rule.Field = text
			case "op":
				rule.Op = text
			}
		case "value":
			rule.Value = value
		case "children":
			children, ok := value.([]any)
			if !ok {
				return nil, errors.New("invalid rule children")
			}
			for _, child := range children {
				nested, err := tracksParseRule(child, depth+1, nodes)
				if err != nil {
					return nil, err
				}
				rule.Children = append(rule.Children, nested)
			}
		default:
			return nil, errors.New("unknown rule field")
		}
	}
	if rule.Kind != "condition" {
		if (rule.Kind != "all" && rule.Kind != "any" && rule.Kind != "not") || len(rule.Children) == 0 ||
			(rule.Kind == "not" && len(rule.Children) != 1) || fields["field"] != nil || fields["op"] != nil || rule.Value != nil {
			return nil, errors.New("invalid rule group")
		}
		return rule, nil
	}
	kind := tracksFieldTypes[rule.Field]
	if tracksCustomField(rule.Field) {
		kind = "text"
	}
	if kind == "" || len(rule.Children) > 0 {
		return nil, errors.New("invalid rule condition")
	}
	if rule.Op == "exists" || rule.Op == "missing" {
		return rule, nil
	}
	validOperator := rule.Op == "eq" || rule.Op == "ne"
	switch kind {
	case "text":
		validOperator = validOperator || rule.Op == "contains" || rule.Op == "not_contains"
		text, ok := rule.Value.(string)
		if !ok || utf8.RuneCountInString(text) > 500 {
			return nil, errors.New("invalid text rule")
		}
	case "boolean":
		if _, ok := rule.Value.(bool); !ok {
			return nil, errors.New("invalid boolean rule")
		}
	case "number", "date":
		if kind == "date" {
			validOperator = rule.Op == "older_than_days" || rule.Op == "newer_than_days"
		} else {
			validOperator = validOperator || rule.Op == "gt" || rule.Op == "gte" || rule.Op == "lt" || rule.Op == "lte"
		}
		number, ok := rule.Value.(json.Number)
		if !ok {
			return nil, errors.New("invalid numeric rule")
		}
		n, err := number.Float64()
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || (kind == "date" && n < 0) {
			return nil, errors.New("invalid numeric rule")
		}
	}
	if !validOperator {
		return nil, errors.New("invalid rule operator")
	}
	return rule, nil
}
