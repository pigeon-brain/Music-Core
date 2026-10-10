package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"unicode"
	"unicode/utf8"
)

type mixRecipeInput struct {
	Name    string
	Recipe  map[string]any
	Version *big.Int
}

func mixRecipeName(value any, maximum int) (string, error) {
	text, ok := value.(string)
	if !ok || utf8.RuneCountInString(text) < 1 || utf8.RuneCountInString(text) > maximum {
		return "", errors.New("invalid mix name length")
	}
	text = strings.TrimFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f })
	if text == "" {
		return "", errors.New("empty mix name")
	}
	return text, nil
}

func mixRecipeInteger(value any, minimum, maximum int64) (json.Number, error) {
	number, err := tracksInteger(value, true)
	if err != nil || !number.IsInt64() || number.Int64() < minimum || number.Int64() > maximum {
		return "", errors.New("invalid mix integer")
	}
	return json.Number(number.String()), nil
}

func mixRecipeUUID(value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	text, ok := value.(string)
	if !ok {
		return nil, errors.New("invalid mix UUID")
	}
	return tracksUUID(text)
}

func normalizeMixSource(value any) (map[string]any, error) {
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("invalid mix source")
	}
	source := map[string]any{"kind": "library", "weight": json.Number("100"), "playlist_id": nil, "seed_asset_id": nil, "rule": nil}
	for key, value := range fields {
		var err error
		switch key {
		case "name":
			value, err = mixRecipeName(value, 100)
		case "kind":
			if value != "library" && value != "playlist" && value != "sonic" {
				err = errors.New("invalid mix source kind")
			}
		case "weight":
			value, err = mixRecipeInteger(value, 1, 1000)
		case "playlist_id", "seed_asset_id":
			value, err = mixRecipeUUID(value)
		case "rule":
			if value != nil {
				value, err = normalizedRuleDocument(value)
			}
		case "fallback":
			if value != "metadata" {
				err = errors.New("invalid mix fallback")
			}
		default:
			err = fmt.Errorf("unknown mix source field %s", key)
		}
		if err != nil {
			return nil, err
		}
		source[key] = value
	}
	if _, exists := source["name"]; !exists {
		return nil, errors.New("missing mix source name")
	}
	if (source["playlist_id"] != nil) != (source["kind"] == "playlist") || (source["seed_asset_id"] != nil) != (source["kind"] == "sonic") {
		return nil, errors.New("mix source reference does not match kind")
	}
	if source["fallback"] != nil && source["kind"] != "sonic" {
		return nil, errors.New("fallback requires sonic source")
	}
	return source, nil
}

func normalizeMixRecipe(value any) (map[string]any, error) {
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("invalid mix recipe")
	}
	recipe := map[string]any{"count": json.Number("30"), "artist_gap": json.Number("0"), "album_gap": json.Number("0"),
		"exclude_recent": json.Number("30"), "exclude_asset_ids": []any{}, "rule": nil}
	for key, value := range fields {
		var err error
		switch key {
		case "sources":
			rows, ok := value.([]any)
			if !ok || len(rows) < 1 || len(rows) > 16 {
				return nil, errors.New("invalid mix sources")
			}
			sources := make([]any, len(rows))
			for i, row := range rows {
				if sources[i], err = normalizeMixSource(row); err != nil {
					return nil, err
				}
			}
			value = sources
		case "count":
			value, err = mixRecipeInteger(value, 1, 500)
		case "artist_gap", "album_gap":
			value, err = mixRecipeInteger(value, 0, 100)
		case "exclude_recent":
			value, err = mixRecipeInteger(value, 0, 1000)
		case "exclude_asset_ids":
			rows, ok := value.([]any)
			if !ok || len(rows) > 5000 {
				return nil, errors.New("invalid mix excluded assets")
			}
			ids := make([]any, len(rows))
			for i, row := range rows {
				if row == nil {
					return nil, errors.New("null mix excluded asset")
				}
				if ids[i], err = mixRecipeUUID(row); err != nil {
					return nil, err
				}
			}
			value = ids
		case "rule":
			if value != nil {
				value, err = normalizedRuleDocument(value)
			}
		default:
			err = fmt.Errorf("unknown mix recipe field %s", key)
		}
		if err != nil {
			return nil, err
		}
		recipe[key] = value
	}
	if _, exists := recipe["sources"]; !exists {
		return nil, errors.New("missing mix sources")
	}
	return recipe, nil
}

// Invalid inputs retain the original body for Python's detailed 422 response.
// Every validated Recipe field is normalized here before a PostgreSQL write.
func parseMixRecipeInput(raw []byte) (mixRecipeInput, error) {
	input := mixRecipeInput{}
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return input, errors.New("invalid mix save body")
	}
	for key, value := range fields {
		var err error
		switch key {
		case "name":
			input.Name, err = mixRecipeName(value, 200)
		case "recipe":
			input.Recipe, err = normalizeMixRecipe(value)
		case "expected_version":
			input.Version, err = tracksInteger(value, true)
			if err == nil && input.Version.Sign() < 0 {
				err = errors.New("negative mix version")
			}
		default:
			err = fmt.Errorf("unknown mix save field %s", key)
		}
		if err != nil {
			return input, err
		}
	}
	if input.Name == "" || input.Recipe == nil || input.Version == nil {
		return input, errors.New("missing mix save field")
	}
	return input, nil
}

// Python's dict equality compares integer, float and boolean JSON scalars by
// value. Creation retries must work across Python and Go serialization.
func mixRecipeJSONEqual(left, right any) bool {
	number := func(value any) (*big.Rat, bool) {
		switch value := value.(type) {
		case json.Number:
			if strings.ContainsAny(string(value), ".eE") {
				f, err := value.Float64()
				if err != nil {
					return nil, false
				}
				n := new(big.Rat).SetFloat64(f)
				return n, n != nil
			}
			n, ok := new(big.Rat).SetString(string(value))
			return n, ok
		case bool:
			if value {
				return big.NewRat(1, 1), true
			}
			return big.NewRat(0, 1), true
		}
		return nil, false
	}
	if l, ok := number(left); ok {
		r, ok := number(right)
		return ok && l.Cmp(r) == 0
	}
	switch left := left.(type) {
	case nil:
		return right == nil
	case string:
		r, ok := right.(string)
		return ok && left == r
	case []any:
		r, ok := right.([]any)
		if !ok || len(left) != len(r) {
			return false
		}
		for i, item := range left {
			if !mixRecipeJSONEqual(item, r[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		r, ok := right.(map[string]any)
		if !ok || len(left) != len(r) {
			return false
		}
		for key, item := range left {
			value, exists := r[key]
			if !exists || !mixRecipeJSONEqual(item, value) {
				return false
			}
		}
		return true
	}
	return false
}
