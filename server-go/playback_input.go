package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type playbackCommand struct {
	Payload         map[string]any
	Action          string
	CommandID       string
	ExpectedVersion int64
}

// Pydantic accepts canonical, compact, braced canonical and lower-case URN
// UUID forms. It does not accept arbitrary extra braces or misplaced hyphens.
func playbackUUID(value any) (string, error) {
	text, ok := value.(string)
	if !ok {
		return "", errors.New("invalid playback UUID")
	}
	switch len(text) {
	case 32:
		text = text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:]
	case 38:
		if text[0] != '{' || text[37] != '}' {
			return "", errors.New("invalid playback UUID")
		}
		text = text[1:37]
	case 45:
		if !strings.HasPrefix(text, "urn:uuid:") {
			return "", errors.New("invalid playback UUID")
		}
		text = text[9:]
	}
	if !validUUID(text) {
		return "", errors.New("invalid playback UUID")
	}
	return strings.ToLower(text), nil
}

var playbackFloatText = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

func playbackFloat(value any) (json.Number, error) {
	var text string
	switch v := value.(type) {
	case json.Number:
		text = string(v)
		if !strings.ContainsAny(text, ".eE") && text == "-0" {
			text = "0" // Python json.loads decodes integer -0 as integer 0.
		}
	case bool:
		text = "0"
		if v {
			text = "1"
		}
	case string:
		text = strings.TrimSpace(v)
		// Pydantic's decimal parser removes isolated internal underscores,
		// including next to a sign, decimal point or exponent marker.
		if strings.HasPrefix(text, "_") || strings.HasSuffix(text, "_") || strings.Contains(text, "__") {
			return "", errors.New("invalid playback float")
		}
		text = strings.ReplaceAll(text, "_", "")
	default:
		return "", errors.New("invalid playback float")
	}
	if !playbackFloatText.MatchString(text) {
		return "", errors.New("invalid playback float")
	}
	number, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) || number < 0 || number > 86400 {
		return "", errors.New("invalid playback position")
	}
	return playbackFloatNumber(number), nil
}

func playbackFloatNumber(number float64) json.Number {
	text := strconv.FormatFloat(number, 'g', -1, 64)
	if !strings.ContainsAny(text, ".eE") {
		text += ".0"
	}
	return json.Number(text)
}

// catalog_query is an unconstrained dict in QueueSource, not a TracksQuery.
// Preserve its values while matching Python json.loads' integer/float types.
func playbackJSONValue(value any) (any, error) {
	switch v := value.(type) {
	case json.Number:
		if strings.ContainsAny(string(v), ".eE") {
			number, err := v.Float64()
			if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
				return nil, errors.New("unsupported playback JSON float")
			}
			return playbackFloatNumber(number), nil
		}
		if len(strings.TrimPrefix(string(v), "-")) > 4300 {
			return nil, errors.New("unsupported playback JSON integer")
		}
		number, ok := new(big.Int).SetString(string(v), 10)
		if !ok {
			return nil, errors.New("invalid playback JSON integer")
		}
		return json.Number(number.String()), nil
	case map[string]any:
		result := make(map[string]any, len(v))
		for key, item := range v {
			var err error
			if result[key], err = playbackJSONValue(item); err != nil {
				return nil, err
			}
		}
		return result, nil
	case []any:
		result := make([]any, len(v))
		for i, item := range v {
			var err error
			if result[i], err = playbackJSONValue(item); err != nil {
				return nil, err
			}
		}
		return result, nil
	default:
		return value, nil
	}
}

func playbackCatalog(value any) (map[string]any, error) {
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("invalid playback catalog")
	}
	result := map[string]any{"album_id": nil, "artist": nil, "artist_id": nil}
	for key, value := range fields {
		var err error
		switch key {
		case "kind":
			if value != "library" && value != "album" && value != "artist" {
				return nil, errors.New("invalid playback catalog kind")
			}
		case "album_id", "artist_id":
			if value != nil {
				value, err = playbackUUID(value)
			}
		case "artist":
			if value != nil {
				text, ok := value.(string)
				if !ok || utf8.RuneCountInString(text) < 1 || utf8.RuneCountInString(text) > 500 || documentStrip(text) == "" {
					err = errors.New("invalid playback artist")
				}
			}
		default:
			return nil, errors.New("unknown playback catalog field")
		}
		if err != nil {
			return nil, err
		}
		result[key] = value
	}
	if result["kind"] == nil || (result["album_id"] != nil) != (result["kind"] == "album") {
		return nil, errors.New("playback album scope differs")
	}
	artists := 0
	for _, key := range []string{"artist", "artist_id"} {
		if result[key] != nil {
			artists++
		}
	}
	if result["kind"] == "artist" && artists != 1 || result["kind"] != "artist" && artists != 0 {
		return nil, errors.New("playback artist scope differs")
	}
	return result, nil
}

func playbackCollection(value any) (map[string]any, error) {
	fields, ok := value.(map[string]any)
	if !ok || len(fields) != 3 || (fields["kind"] != "album" && fields["kind"] != "playlist") {
		return nil, errors.New("invalid playback collection")
	}
	id, err := playbackUUID(fields["id"])
	revision, ok := fields["expected_revision"].(string)
	if err != nil || !ok || len(revision) != 64 {
		return nil, errors.New("invalid playback collection reference")
	}
	for _, c := range revision {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return nil, errors.New("invalid playback collection revision")
		}
	}
	return map[string]any{"kind": fields["kind"], "id": id, "expected_revision": revision}, nil
}

func playbackSource(value any) (map[string]any, error) {
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("invalid playback source")
	}
	result := map[string]any{"asset_ids": nil, "playlist_id": nil, "expected_playlist_version": nil,
		"collection": nil, "catalog": nil, "catalog_query": nil}
	for key, value := range fields {
		if _, known := result[key]; !known {
			return nil, errors.New("unknown playback source field")
		}
		if value == nil {
			continue
		}
		var err error
		switch key {
		case "asset_ids":
			rows, ok := value.([]any)
			if !ok || len(rows) < 1 || len(rows) > 20000 {
				return nil, errors.New("invalid playback asset list")
			}
			ids := make([]any, len(rows))
			for i, row := range rows {
				if ids[i], err = playbackUUID(row); err != nil {
					return nil, err
				}
			}
			value = ids
		case "playlist_id":
			value, err = playbackUUID(value)
		case "expected_playlist_version":
			if number, ok := value.(json.Number); ok && !strings.ContainsAny(string(number), ".eE") && len(strings.TrimPrefix(string(number), "-")) > 4300 {
				return nil, errors.New("unsupported playback playlist integer")
			}
			var number *big.Int
			number, err = playlistInteger(value)
			if err == nil {
				if number.Sign() < 1 {
					err = errors.New("invalid playback playlist version")
				} else {
					value = json.Number(number.String())
				}
			}
		case "collection":
			value, err = playbackCollection(value)
		case "catalog":
			value, err = playbackCatalog(value)
		case "catalog_query":
			if _, ok := value.(map[string]any); !ok {
				err = errors.New("invalid playback catalog query")
			} else {
				value, err = playbackJSONValue(value)
			}
		}
		if err != nil {
			return nil, err
		}
		result[key] = value
	}
	sources := 0
	for _, key := range []string{"asset_ids", "playlist_id", "collection", "catalog", "catalog_query"} {
		if result[key] != nil {
			sources++
		}
	}
	if sources != 1 || result["expected_playlist_version"] != nil && result["playlist_id"] == nil {
		return nil, errors.New("playback source selection differs")
	}
	return result, nil
}

func parsePlaybackCommand(raw []byte) (playbackCommand, error) {
	input := playbackCommand{}
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return input, errors.New("invalid playback command body")
	}
	optional := []string{"source", "entry_id", "before_entry_id", "position", "start_index", "start_asset_id",
		"repeat_mode", "shuffled", "play_when_ready", "random_start"}
	payload := make(map[string]any, len(optional)+3)
	for _, key := range optional {
		payload[key] = nil
	}
	for key, value := range fields {
		var err error
		switch key {
		case "command_id":
			input.CommandID, err = playbackUUID(value)
			value = input.CommandID
		case "expected_version":
			var number *big.Int
			number, err = playlistInteger(value)
			if err == nil {
				if number.Sign() < 1 {
					err = errors.New("unsupported playback version")
				} else {
					input.ExpectedVersion = -1 // Valid positive overflow cannot match a DB version.
					if number.IsInt64() {
						input.ExpectedVersion = number.Int64()
					}
					value = json.Number(number.String())
				}
			}
		case "action":
			var ok bool
			input.Action, ok = value.(string)
			if !ok {
				err = errors.New("invalid playback action")
			}
		case "source":
			if value != nil {
				value, err = playbackSource(value)
			}
		case "entry_id", "before_entry_id", "start_asset_id":
			if value != nil {
				value, err = playbackUUID(value)
			}
		case "position":
			if value != nil {
				value, err = playbackFloat(value)
			}
		case "start_index":
			if value != nil {
				var number *big.Int
				number, err = playlistInteger(value)
				if err == nil {
					if !number.IsInt64() || number.Sign() < 0 || number.Int64() >= 20000 {
						err = errors.New("invalid playback start index")
					} else {
						value = json.Number(number.String())
					}
				}
			}
		case "repeat_mode":
			if value != nil && value != "off" && value != "all" && value != "one" {
				err = errors.New("invalid playback repeat mode")
			}
		case "shuffled", "play_when_ready", "random_start":
			if value != nil {
				value, err = tracksBool(value)
			}
		default:
			return input, errors.New("unknown playback command field")
		}
		if err != nil {
			return input, err
		}
		payload[key] = value
	}
	if input.CommandID == "" || input.ExpectedVersion == 0 {
		return input, errors.New("missing playback command identity")
	}
	var permitted, required []string
	switch input.Action {
	case "replace":
		permitted = []string{"source", "start_index", "start_asset_id", "play_when_ready", "random_start"}
		required = []string{"source"}
	case "append", "insert_next":
		permitted, required = []string{"source"}, []string{"source"}
	case "move":
		permitted, required = []string{"entry_id", "before_entry_id"}, []string{"entry_id"}
	case "remove":
		permitted, required = []string{"entry_id"}, []string{"entry_id"}
	case "select":
		permitted, required = []string{"entry_id", "play_when_ready"}, []string{"entry_id"}
	case "seek":
		permitted, required = []string{"position"}, []string{"position"}
	case "repeat":
		permitted, required = []string{"repeat_mode"}, []string{"repeat_mode"}
	case "shuffle":
		permitted, required = []string{"shuffled"}, []string{"shuffled"}
	case "clear", "play", "pause", "stop", "next", "previous", "release_output":
	default:
		return input, errors.New("invalid playback action")
	}
	allowed := make(map[string]bool, len(permitted))
	for _, key := range permitted {
		allowed[key] = true
	}
	for _, key := range optional {
		if payload[key] != nil && !allowed[key] {
			return input, errors.New("unexpected playback action field")
		}
	}
	for _, key := range required {
		if payload[key] == nil {
			return input, errors.New("missing playback action field")
		}
	}
	if payload["start_index"] != nil && payload["start_asset_id"] != nil || payload["random_start"] == true && (payload["start_index"] != nil || payload["start_asset_id"] != nil) {
		return input, errors.New("conflicting playback start selection")
	}
	input.Payload = payload
	return input, nil
}

func parsePlaybackNewSession(raw []byte) (id string, name string, err error) {
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || len(fields) != 2 {
		return "", "", errors.New("invalid playback session body")
	}
	id, err = playbackUUID(fields["id"])
	name, ok := fields["name"].(string)
	if err != nil || !ok || utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 200 {
		return "", "", errors.New("invalid playback session input")
	}
	return id, name, nil
}

// Python ensure_ascii=False leaves all Unicode (including DEL, U+2028 and
// U+2029) literal, and escapes only JSON delimiters and ASCII controls.
func playbackJSONString(value string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			if r < 32 {
				fmt.Fprintf(&out, `\u%04x`, r)
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}

func playbackCompactJSON(value any) (string, error) {
	switch v := value.(type) {
	case string:
		if !utf8.ValidString(v) {
			return "", errors.New("invalid playback JSON Unicode")
		}
		return playbackJSONString(v), nil
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			if !utf8.ValidString(key) {
				return "", errors.New("invalid playback JSON key")
			}
			keys = append(keys, key)
		}
		// UTF-8 byte order and Python Unicode code-point order agree.
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, key := range keys {
			raw, err := playbackCompactJSON(v[key])
			if err != nil {
				return "", err
			}
			parts[i] = playbackJSONString(key) + ":" + raw
		}
		return "{" + strings.Join(parts, ",") + "}", nil
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			raw, err := playbackCompactJSON(item)
			if err != nil {
				return "", err
			}
			parts[i] = raw
		}
		return "[" + strings.Join(parts, ",") + "]", nil
	default:
		return pythonCompactJSON(value)
	}
}

func playbackCommandHash(cmd playbackCommand) (string, error) {
	// Clone only the maps receipt() edits; hashing must not delete defaults from
	// the normalized command used by source resolution and state transitions.
	copyMap := func(source map[string]any) map[string]any {
		copy := make(map[string]any, len(source))
		for key, value := range source {
			copy[key] = value
		}
		return copy
	}
	payload := copyMap(cmd.Payload)
	for _, key := range []string{"play_when_ready", "random_start", "start_asset_id"} {
		if payload[key] == nil {
			delete(payload, key)
		}
	}
	if source, ok := payload["source"].(map[string]any); ok {
		source = copyMap(source)
		payload["source"] = source
		if catalog, ok := source["catalog"].(map[string]any); ok && catalog["artist_id"] == nil {
			catalog = copyMap(catalog)
			delete(catalog, "artist_id")
			source["catalog"] = catalog
		}
		for _, key := range []string{"catalog_query", "catalog", "collection"} {
			if source[key] == nil {
				delete(source, key)
			}
		}
	}
	raw, err := playbackCompactJSON(map[string]any{"action": cmd.Action, "body": payload})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(digest[:]), nil
}
