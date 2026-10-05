package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

type preferenceInput struct {
	Version   int64
	Operation string
	Fields    map[string]any
}

// Preserve absent vs explicit null fields and Pydantic's normalized scalar
// values. Unsupported validation edge cases still use the compatibility route.
func parsePreferenceInput(raw []byte) (preferenceInput, error) {
	input := preferenceInput{Fields: map[string]any{}}
	var fields map[string]any
	if err := tracksDecode(raw, &fields); err != nil || fields == nil {
		return input, errors.New("invalid preference input")
	}
	for key, value := range fields {
		switch key {
		case "expected_version":
			number, err := tracksInteger(value, true)
			if err != nil || !number.IsInt64() || number.Sign() < 0 {
				return input, errors.New("invalid preference version")
			}
			input.Version = number.Int64()
			value = json.Number(number.String())
		case "operation_id":
			if value != nil {
				text, ok := value.(string)
				if !ok {
					return input, errors.New("invalid preference operation")
				}
				id, err := tracksUUID(text)
				if err != nil {
					return input, err
				}
				input.Operation, value = id, id
			}
		case "favorite":
			if value != nil {
				flag, err := tracksBool(value)
				if err != nil {
					return input, err
				}
				value = flag
			}
		case "rating":
			if value != nil {
				number, ok := value.(json.Number)
				if !ok {
					return input, errors.New("invalid preference rating")
				}
				rating, err := number.Float64()
				if err != nil || math.IsInf(rating, 0) || math.IsNaN(rating) || rating < 0 || rating > 5 || math.Trunc(rating*2) != rating*2 {
					return input, errors.New("invalid preference rating")
				}
				// Python serializes a strict float as 1.0, including input 1.
				text := strconv.FormatFloat(rating, 'f', 1, 64)
				value = json.Number(text)
			}
		default:
			return input, errors.New("unknown preference field")
		}
		input.Fields[key] = value
	}
	if _, ok := input.Fields["expected_version"]; !ok {
		return input, errors.New("missing preference version")
	}
	_, favorite := input.Fields["favorite"]
	_, rating := input.Fields["rating"]
	if !favorite && !rating {
		return input, errors.New("empty preference change")
	}
	return input, nil
}

// Python json.dumps(sort_keys=True) uses ASCII escapes and spaced separators.
// Receipts must be interchangeable between the old and new server, including
// Unicode asset IDs, explicit nulls, normalized UUIDs, floats and negative zero.
func preferenceJSONString(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range text {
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
			if r < 32 || r >= 127 {
				if r > 0xffff {
					r -= 0x10000
					fmt.Fprintf(&out, `\u%04x\u%04x`, 0xd800+(r>>10), 0xdc00+(r&0x3ff))
				} else {
					fmt.Fprintf(&out, `\u%04x`, r)
				}
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}

func (input preferenceInput) hash(asset string) string {
	fields := map[string]any{"asset_id": asset}
	keys := []string{"asset_id"}
	for key, value := range input.Fields {
		fields[key] = value
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var out strings.Builder
	out.WriteByte('{')
	for i, key := range keys {
		if i != 0 {
			out.WriteString(", ")
		}
		out.WriteString(preferenceJSONString(key))
		out.WriteString(": ")
		switch value := fields[key].(type) {
		case string:
			out.WriteString(preferenceJSONString(value))
		case json.Number:
			out.WriteString(string(value))
		case bool:
			out.WriteString(strconv.FormatBool(value))
		case nil:
			out.WriteString("null")
		}
	}
	out.WriteByte('}')
	digest := sha256.Sum256([]byte(out.String()))
	return hex.EncodeToString(digest[:])
}

func (input preferenceInput) apply(values map[string]any) {
	for _, key := range []string{"favorite", "rating"} {
		if value, exists := input.Fields[key]; exists {
			if value == nil {
				delete(values, key)
			} else {
				values[key] = value
			}
		}
	}
}
