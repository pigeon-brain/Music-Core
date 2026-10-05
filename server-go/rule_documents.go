package main

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// encoding/json replaces unpaired UTF-16 escapes with U+FFFD. Delegate those
// inputs rather than silently rewriting a saved name, rule or receipt hash.
func documentJSONUnicode(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw) || raw[i] != 'u' {
			continue
		}
		if i+4 >= len(raw) {
			return false
		}
		r, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if r >= 0xdc00 && r <= 0xdfff {
			return false
		}
		if r >= 0xd800 && r <= 0xdbff {
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return false
			}
			low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
			if err != nil || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return true
}

// Saved documents retain Rule.model_dump defaults and their original values.
// SQL normalization is for comparison/search, not for rewriting saved rules.
func normalizedRuleDocument(value any) (map[string]any, error) {
	nodes := 0
	rule, err := tracksParseRule(value, 0, &nodes)
	if err != nil {
		return nil, err
	}
	var document func(*tracksRule) map[string]any
	document = func(r *tracksRule) map[string]any {
		children := make([]any, len(r.Children))
		for i, c := range r.Children {
			children[i] = document(c)
		}
		var field, op any
		if r.Field != "" {
			field = r.Field
		}
		if r.Op != "" {
			op = r.Op
		}
		return map[string]any{"kind": r.Kind, "children": children, "field": field, "op": op, "value": r.Value}
	}
	return document(rule), nil
}

func documentStrip(text string) string {
	return strings.TrimFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f })
}

// Python json.dumps(sort_keys=True,separators=(',',':'),ensure_ascii=True).
// Existing mutation receipts must be readable by either server.
func pythonCompactJSON(value any) (string, error) {
	switch v := value.(type) {
	case nil:
		return "null", nil
	case string:
		return preferenceJSONString(v), nil
	case bool:
		return strconv.FormatBool(v), nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, key := range keys {
			raw, err := pythonCompactJSON(v[key])
			if err != nil {
				return "", err
			}
			parts[i] = preferenceJSONString(key) + ":" + raw
		}
		return "{" + strings.Join(parts, ",") + "}", nil
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			raw, err := pythonCompactJSON(item)
			if err != nil {
				return "", err
			}
			parts[i] = raw
		}
		return "[" + strings.Join(parts, ",") + "]", nil
	case json.Number:
		if !strings.ContainsAny(string(v), ".eE") {
			number, ok := new(big.Int).SetString(string(v), 10)
			if !ok {
				return "", errors.New("invalid JSON integer")
			}
			return number.String(), nil
		}
		number, err := v.Float64()
		if err != nil || math.IsInf(number, 0) || math.IsNaN(number) {
			return "", errors.New("invalid JSON float")
		}
		// Python uses fixed notation in [1e-4,1e16), exponent notation outside it.
		format := byte('g')
		if number == 0 || math.Abs(number) >= 1e-4 && math.Abs(number) < 1e16 {
			format = 'f'
		}
		raw := strconv.FormatFloat(number, format, -1, 64)
		if !strings.ContainsAny(raw, ".e") {
			raw += ".0"
		}
		return raw, nil
	default:
		return "", errors.New("unsupported saved document value")
	}
}
