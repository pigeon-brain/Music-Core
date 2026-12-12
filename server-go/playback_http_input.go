package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Out-of-range positive known versions are valid Python inputs, but cannot
// equal a PostgreSQL integer version. -1 retains that unmatched meaning.
func parsePlaybackKnownQuery(values url.Values, key string) (*int64, error) {
	items, exists := values[key]
	if !exists || len(items) == 0 {
		return nil, nil
	}
	n, err := playlistInteger(items[len(items)-1])
	if err != nil || n.Sign() < 1 {
		return nil, errors.New("invalid known playback version")
	}
	value := int64(-1)
	if n.IsInt64() {
		value = n.Int64()
	}
	return &value, nil
}
func parsePlaybackProfileUUID(value string) (string, error) { return playbackUUID(value) }

func playbackHTTPIssue(kind string, loc []any, msg string, input any, context map[string]any) map[string]any {
	result := map[string]any{"type": kind, "loc": loc, "msg": msg, "input": input}
	if context != nil {
		result["ctx"] = context
	}
	return result
}
func playbackHTTPValueError(loc []any, message string, input any) map[string]any {
	return playbackHTTPIssue("value_error", loc, "Value error, "+message, input, map[string]any{"error": map[string]any{}})
}
func playbackHTTPQueryValidation(values url.Values, key string) map[string]any {
	items := values[key]
	var input any
	if len(items) > 0 {
		input = items[len(items)-1]
	}
	spec := playbackHTTPField{Kind: "int", Min: 1, HasMin: true}
	issues := playbackHTTPFieldIssues(spec, input, []any{"query", key})
	if len(issues) == 0 {
		issues = append(issues, playbackHTTPValueError([]any{"query", key}, "버전 값이 올바르지 않습니다.", input))
	}
	return map[string]any{"detail": issues}
}
func playbackHTTPPathValidation(key string, value any) map[string]any {
	issues := playbackHTTPUUIDIssues(value, []any{"path", key})
	if len(issues) == 0 {
		issues = append(issues, playbackHTTPValueError([]any{"path", key}, "식별자가 올바르지 않습니다.", value))
	}
	return map[string]any{"detail": issues}
}

type playbackHTTPField struct {
	Key, Kind, Nested                        string
	Required, Nullable, HasMin, ExclusiveMax bool
	Min, Max                                 int64
	Choices                                  []any
}

var playbackHTTPSchemas = func() map[string][]playbackHTTPField {
	u := func(key string, required bool) playbackHTTPField {
		return playbackHTTPField{Key: key, Kind: "uuid", Required: required, Nullable: !required}
	}
	i := func(key string, required bool, min, max int64) playbackHTTPField {
		return playbackHTTPField{Key: key, Kind: "int", Required: required, Min: min, Max: max, HasMin: true}
	}
	s := func(key string, required bool, min, max int64) playbackHTTPField {
		return playbackHTTPField{Key: key, Kind: "string", Required: required, Min: min, Max: max}
	}
	b := func(key string, required bool) playbackHTTPField {
		return playbackHTTPField{Key: key, Kind: "bool", Required: required}
	}
	l := func(key string, required bool, choices ...string) playbackHTTPField {
		f := playbackHTTPField{Key: key, Kind: "literal", Required: required}
		for _, c := range choices {
			f.Choices = append(f.Choices, c)
		}
		return f
	}
	n := func(key, nested string, required, nullable bool) playbackHTTPField {
		return playbackHTTPField{Key: key, Kind: "model", Nested: nested, Required: required, Nullable: nullable}
	}
	f := func(key string, required, nullable bool, max int64) playbackHTTPField {
		return playbackHTTPField{Key: key, Kind: "float", Required: required, Nullable: nullable, HasMin: true, Max: max}
	}
	optional := func(field playbackHTTPField) playbackHTTPField { field.Nullable = true; return field }
	identity := []playbackHTTPField{u("command_id", true), i("expected_version", true, 1, 0)}
	lease := []playbackHTTPField{i("generation", true, 1, 0), s("lease_token", true, 32, 128)}
	combine := func(left, right []playbackHTTPField) []playbackHTTPField {
		return append(append([]playbackHTTPField{}, left...), right...)
	}
	result := map[string][]playbackHTTPField{
		"new":              {u("id", true), s("name", true, 1, 200)},
		"command":          combine(identity, []playbackHTTPField{l("action", true, "replace", "append", "insert_next", "move", "remove", "clear", "select", "play", "pause", "stop", "next", "previous", "seek", "release_output", "repeat", "shuffle"), n("source", "source", false, true), u("entry_id", false), u("before_entry_id", false), f("position", false, true, 86400), optional(i("start_index", false, 0, 20000)), u("start_asset_id", false), optional(l("repeat_mode", false, "off", "all", "one")), optional(b("shuffled", false)), optional(b("play_when_ready", false)), optional(b("random_start", false))}),
		"claim":            combine(identity, []playbackHTTPField{u("client_id", true), s("label", true, 1, 100), b("takeover", false), optional(b("paused_only", false)), u("selection_id", false)}),
		"report":           combine(lease, []playbackHTTPField{n("context", "context", false, true), i("sequence", true, 1, 0), i("transport_revision", true, 1, 0), u("entry_id", false), l("state", true, "loading", "playing", "paused", "stopped", "ended", "blocked", "error"), f("position", true, false, 86400), optional(l("error", false, "autoplay", "media_unsupported", "network", "file_unavailable", "decode", "unknown", "track_level_pending", "track_level_failed"))}),
		"prepare":          combine(lease, []playbackHTTPField{i("expected_version", true, 1, 0), b("track_level_only", false)}),
		"ticket":           combine(lease, []playbackHTTPField{n("context", "context", false, true), f("start", false, false, 86400)}),
		"transition":       combine(combine(identity, lease), []playbackHTTPField{s("prepared_token", true, 64, 2048), i("sequence", true, 1, 0), f("previous_position", true, false, 86400), f("position", true, false, 15)}),
		"autodj":           {u("command_id", true), i("expected_version", true, 1, 0), b("enabled", true), u("recipe_id", false), i("target", false, 2, 100), i("low_water", false, 0, 30), l("sonic_seed_mode", false, "fixed", "current", "queue_tail")},
		"preferences_save": {i("expected_version", true, 0, 0), n("preferences", "preferences", true, false)},
		"source":           {{Key: "asset_ids", Kind: "uuid_list", Nullable: true, Min: 1, Max: 20000}, u("playlist_id", false), optional(i("expected_playlist_version", false, 1, 0)), n("collection", "collection", false, true), n("catalog", "catalog", false, true), {Key: "catalog_query", Kind: "dict", Nullable: true}},
		"collection":       {l("kind", true, "album", "playlist"), u("id", true), {Key: "expected_revision", Kind: "revision", Required: true}},
		"catalog":          {l("kind", true, "library", "album", "artist"), u("album_id", false), optional(s("artist", false, 1, 500)), u("artist_id", false)},
		"context":          {u("profile_id", true), l("network", false, "metered", "unmetered", "unknown"), optional(s("network_status", false, 0, 240)), l("route", false, "bluetooth", "usb", "wired", "speaker", "hdmi", "unknown"), s("device_name", false, 0, 160), b("route_verified", false), optional(i("max_sample_rate", false, 8000, 768000)), optional(i("pcm_sample_rate", false, 8000, 768000)), optional(s("pcm_encoding", false, 0, 32)), optional(i("max_stream_kbps", false, 8, 100000)), optional(l("platform", false, "android", "windows", "linux", "browser")), optional(s("route_status", false, 0, 240)), optional(i("os_sample_rate", false, 8000, 768000)), optional(s("os_encoding", false, 0, 64)), optional(i("os_channels", false, 1, 64)), optional(s("os_format_source", false, 0, 80)), optional(i("mix_sample_rate", false, 8000, 768000)), optional(s("mix_encoding", false, 0, 64)), optional(s("bluetooth_codec", false, 0, 64)), optional(i("bluetooth_sample_rate", false, 8000, 768000)), optional(i("bluetooth_bit_depth", false, 8, 64)), optional(s("bluetooth_status", false, 0, 240))},
		"preferences":      {l("mode", false, "auto", "original", "custom"), l("network_mode", false, "auto", "metered", "unmetered")},
	}
	for _, key := range []string{"metered_kbps", "unmetered_kbps", "bluetooth_kbps", "custom_kbps"} {
		field := playbackHTTPField{Key: key, Kind: "literal"}
		if key != "custom_kbps" {
			field.Choices = append(field.Choices, 0)
		}
		for _, bitrate := range []int{64, 96, 128, 160, 192, 256, 320} {
			field.Choices = append(field.Choices, bitrate)
		}
		result["preferences"] = append(result["preferences"], field)
	}
	for j, field := range result["command"] {
		if field.Key == "start_index" {
			result["command"][j].ExclusiveMax = true
		}
	}
	result["lease"] = lease
	return result
}()

func playbackHTTPUUIDIssues(value any, loc []any) []map[string]any {
	if _, err := playbackUUID(value); err == nil {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return []map[string]any{playbackHTTPIssue("uuid_type", loc, "UUID input should be a string, bytes or UUID object", value, nil)}
	}
	clean := strings.TrimPrefix(text, "urn:uuid:")
	if len(clean) >= 2 && clean[0] == '{' && clean[len(clean)-1] == '}' {
		clean = clean[1 : len(clean)-1]
	}
	message := ""
	for at, c := range clean {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' || c == '-') {
			message = fmt.Sprintf("invalid character: found `%c` at %d", c, at+1)
			break
		}
	}
	if message == "" {
		message = fmt.Sprintf("invalid length: expected length 32 for simple format, found %d", len(clean))
	}
	return []map[string]any{playbackHTTPIssue("uuid_parsing", loc, "Input should be a valid UUID, "+message, value, map[string]any{"error": message})}
}

func playbackHTTPLiteralExpected(choices []any) string {
	parts := make([]string, len(choices))
	for i, value := range choices {
		if text, ok := value.(string); ok {
			parts[i] = "'" + text + "'"
		} else {
			parts[i] = fmt.Sprint(value)
		}
	}
	if len(parts) == 1 {
		return parts[0]
	}
	if len(parts) == 2 {
		return parts[0] + " or " + parts[1]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " or " + parts[len(parts)-1]
}
func playbackHTTPFieldIssues(spec playbackHTTPField, value any, loc []any) []map[string]any {
	if value == nil && spec.Nullable {
		return nil
	}
	issue := func(kind, msg string, ctx map[string]any) []map[string]any {
		return []map[string]any{playbackHTTPIssue(kind, loc, msg, value, ctx)}
	}
	switch spec.Kind {
	case "uuid":
		return playbackHTTPUUIDIssues(value, loc)
	case "model":
		return playbackHTTPModelIssues(spec.Nested, value, loc)
	case "dict":
		if _, ok := value.(map[string]any); !ok {
			return issue("dict_type", "Input should be a valid dictionary", nil)
		}
	case "string", "revision":
		text, ok := value.(string)
		if !ok {
			return issue("string_type", "Input should be a valid string", nil)
		}
		size := int64(utf8.RuneCountInString(text))
		if size < spec.Min {
			suffix := "characters"
			if spec.Min == 1 {
				suffix = "character"
			}
			return issue("string_too_short", fmt.Sprintf("String should have at least %d %s", spec.Min, suffix), map[string]any{"min_length": spec.Min})
		}
		if spec.Max != 0 && size > spec.Max {
			return issue("string_too_long", fmt.Sprintf("String should have at most %d characters", spec.Max), map[string]any{"max_length": spec.Max})
		}
		if spec.Kind == "revision" {
			valid := len(text) == 64
			for _, c := range text {
				valid = valid && (c >= '0' && c <= '9' || c >= 'a' && c <= 'f')
			}
			if !valid {
				return issue("string_pattern_mismatch", "String should match pattern '^[0-9a-f]{64}$'", map[string]any{"pattern": "^[0-9a-f]{64}$"})
			}
		}
	case "bool":
		if _, err := tracksBool(value); err != nil {
			kind, msg := "bool_type", "Input should be a valid boolean"
			if _, ok := value.(string); ok {
				kind, msg = "bool_parsing", "Input should be a valid boolean, unable to interpret input"
			}
			if _, ok := value.(json.Number); ok {
				kind, msg = "bool_parsing", "Input should be a valid boolean, unable to interpret input"
			}
			return issue(kind, msg, nil)
		}
	case "int":
		n, err := playlistInteger(value)
		if err != nil {
			kind, msg := "int_type", "Input should be a valid integer"
			if _, ok := value.(string); ok {
				kind, msg = "int_parsing", "Input should be a valid integer, unable to parse string as an integer"
			}
			if number, ok := value.(json.Number); ok {
				if strings.ContainsAny(string(number), ".eE") {
					kind, msg = "int_from_float", "Input should be a valid integer, got a number with a fractional part"
				} else {
					kind, msg = "int_parsing", "Input should be a valid integer, unable to parse string as an integer"
				}
			}
			return issue(kind, msg, nil)
		}
		if spec.HasMin && n.Cmp(big.NewInt(spec.Min)) < 0 {
			return issue("greater_than_equal", fmt.Sprintf("Input should be greater than or equal to %d", spec.Min), map[string]any{"ge": spec.Min})
		}
		if spec.Max != 0 && (n.Cmp(big.NewInt(spec.Max)) > 0 || spec.ExclusiveMax && n.Cmp(big.NewInt(spec.Max)) == 0) {
			kind, msg, key := "less_than_equal", "less than or equal to", "le"
			if spec.ExclusiveMax {
				kind, msg, key = "less_than", "less than", "lt"
			}
			return issue(kind, fmt.Sprintf("Input should be %s %d", msg, spec.Max), map[string]any{key: spec.Max})
		}
	case "float":
		var text string
		switch n := value.(type) {
		case json.Number:
			text = string(n)
		case string:
			text = strings.TrimSpace(n)
		case bool:
			text = "0"
			if n {
				text = "1"
			}
		default:
			return issue("float_type", "Input should be a valid number", nil)
		}
		parsed, err := strconv.ParseFloat(strings.ReplaceAll(text, "_", ""), 64)
		if err != nil {
			return issue("float_parsing", "Input should be a valid number, unable to parse string as a number", nil)
		}
		if math.IsInf(parsed, 0) || math.IsNaN(parsed) {
			return issue("finite_number", "Input should be a finite number", nil)
		}
		if parsed < float64(spec.Min) {
			return issue("greater_than_equal", fmt.Sprintf("Input should be greater than or equal to %d", spec.Min), map[string]any{"ge": float64(spec.Min)})
		}
		if parsed > float64(spec.Max) {
			return issue("less_than_equal", fmt.Sprintf("Input should be less than or equal to %d", spec.Max), map[string]any{"le": float64(spec.Max)})
		}
	case "literal":
		for _, choice := range spec.Choices {
			if playbackPreparedEqual(value, choice) {
				return nil
			}
		}
		expected := playbackHTTPLiteralExpected(spec.Choices)
		return issue("literal_error", "Input should be "+expected, map[string]any{"expected": expected})
	case "uuid_list":
		values, ok := value.([]any)
		if !ok {
			return issue("list_type", "Input should be a valid list", nil)
		}
		issues := []map[string]any{}
		for i, item := range values {
			child := append(append([]any{}, loc...), i)
			issues = append(issues, playbackHTTPUUIDIssues(item, child)...)
		}
		if len(issues) > 0 {
			return issues
		}
		if int64(len(values)) < spec.Min {
			return issue("too_short", fmt.Sprintf("List should have at least %d item after validation, not %d", spec.Min, len(values)), map[string]any{"field_type": "List", "min_length": spec.Min, "actual_length": len(values)})
		}
		if int64(len(values)) > spec.Max {
			return issue("too_long", fmt.Sprintf("List should have at most %d items after validation, not %d", spec.Max, len(values)), map[string]any{"field_type": "List", "max_length": spec.Max, "actual_length": len(values)})
		}
	}
	return nil
}

func playbackHTTPModelIssues(kind string, value any, loc []any) []map[string]any {
	fields, ok := value.(map[string]any)
	if !ok {
		return []map[string]any{playbackHTTPIssue("model_attributes_type", loc, "Input should be a valid dictionary or object to extract fields from", value, nil)}
	}
	specs, known := playbackHTTPSchemas[kind]
	if !known {
		return nil
	}
	issues := []map[string]any{}
	allowed := map[string]bool{}
	for _, spec := range specs {
		allowed[spec.Key] = true
		item, exists := fields[spec.Key]
		child := append(append([]any{}, loc...), spec.Key)
		if !exists {
			if spec.Required {
				issues = append(issues, playbackHTTPIssue("missing", child, "Field required", value, nil))
			}
			continue
		}
		issues = append(issues, playbackHTTPFieldIssues(spec, item, child)...)
	}
	extras := []string{}
	for key := range fields {
		if !allowed[key] {
			extras = append(extras, key)
		}
	}
	sort.Strings(extras)
	for _, key := range extras {
		child := append(append([]any{}, loc...), key)
		issues = append(issues, playbackHTTPIssue("extra_forbidden", child, "Extra inputs are not permitted", fields[key], nil))
	}
	if len(issues) > 0 {
		return issues
	}
	message := ""
	switch kind {
	case "claim":
		if text, ok := fields["label"].(string); ok && documentStrip(text) == "" {
			message = "출력 장치 이름을 입력하세요."
		}
	case "source":
		count := 0
		for _, key := range []string{"asset_ids", "playlist_id", "collection", "catalog", "catalog_query"} {
			if fields[key] != nil {
				count++
			}
		}
		if count != 1 {
			message = "곡 목록 또는 저장된 재생목록 하나를 선택하세요."
		} else if fields["expected_playlist_version"] != nil && fields["playlist_id"] == nil {
			message = "재생목록 버전에는 재생목록 ID가 필요합니다."
		}
	case "catalog":
		artists := 0
		if fields["artist"] != nil {
			artists++
		}
		if fields["artist_id"] != nil {
			artists++
		}
		expected := 0
		if fields["kind"] == "artist" {
			expected = 1
		}
		if (fields["album_id"] != nil) != (fields["kind"] == "album") || artists != expected {
			message = "재생 범위와 앨범/아티스트가 일치해야 합니다."
		} else if text, ok := fields["artist"].(string); ok && documentStrip(text) == "" {
			message = "아티스트 이름이 필요합니다."
		}
	case "command":
		raw, _ := json.Marshal(fields)
		if _, err := parsePlaybackCommand(raw); err != nil {
			if err.Error() == "missing playback action field" || err.Error() == "unexpected playback action field" {
				message = "재생 명령의 항목이 올바르지 않습니다."
			}
			if err.Error() == "conflicting playback start selection" {
				message = "랜덤 재생에는 시작 위치를 지정할 수 없습니다."
				if fields["start_index"] != nil && fields["start_asset_id"] != nil {
					message = "시작 곡과 시작 위치는 함께 지정할 수 없습니다."
				}
			}
		}
	}
	if message != "" {
		issues = append(issues, playbackHTTPValueError(loc, message, value))
	}
	return issues
}

// Called only after a native parser rejects input. Detailed core field errors
// match the collected FastAPI fixture; unknown taxonomy remains native 422.
// Multiple extra fields are sorted; Python preserves original JSON key order.
// Malformed JSON beyond the two common EOF forms uses a generic native detail.
func playbackHTTPBodyValidation(kind string, raw []byte, cause error) map[string]any {
	loc := []any{"body"}
	var value any
	if len(strings.TrimSpace(string(raw))) == 0 {
		return map[string]any{"detail": []map[string]any{playbackHTTPIssue("missing", loc, "Field required", nil, nil)}}
	}
	if err := tracksDecode(raw, &value); err != nil || !documentJSONUnicode(raw) {
		text := strings.TrimSpace(string(raw))
		position, message := len(raw), "Invalid JSON input"
		if text == "{" {
			message = "Expecting property name enclosed in double quotes"
		} else if strings.HasSuffix(text, ":") {
			message = "Expecting value"
		}
		return map[string]any{"detail": []map[string]any{playbackHTTPIssue("json_invalid", []any{"body", position}, "JSON decode error", map[string]any{}, map[string]any{"error": message})}}
	}
	if value == nil {
		return map[string]any{"detail": []map[string]any{playbackHTTPIssue("missing", loc, "Field required", nil, nil)}}
	}
	issues := playbackHTTPModelIssues(kind, value, loc)
	if len(issues) == 0 {
		issues = append(issues, playbackHTTPValueError(loc, "재생 요청의 항목이 올바르지 않습니다.", value))
	}
	return map[string]any{"detail": issues}
}
