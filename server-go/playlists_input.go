package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

type playlistInput struct {
	Name, Kind, SortBy string
	Entries            []string
	Rule               map[string]any
	Limit              int
	Version            *big.Int
}

var playlistIntegerText = regexp.MustCompile(`^[+-]?[0-9](?:[0-9]|_[0-9])*(?:\.0+)?$`)

// Pydantic coerces JSON floats through float64 and only accepts values that fit
// its signed integer conversion. JSON integer tokens remain arbitrary precision.
func playlistInteger(value any) (*big.Int, error) {
	if number, ok := value.(json.Number); ok && strings.ContainsAny(string(number), ".eE") {
		f, err := number.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f || f >= math.Ldexp(1, 63) || f < -math.Ldexp(1, 63) {
			return nil, errors.New("invalid playlist integer")
		}
		value = json.Number(strconv.FormatFloat(f, 'f', 0, 64))
	}
	if text, ok := value.(string); ok {
		text = strings.TrimSpace(text)
		if len(text) > 4300 || !playlistIntegerText.MatchString(text) {
			return nil, errors.New("invalid playlist integer string")
		}
		value = strings.ReplaceAll(text, "_", "")
	}
	return tracksInteger(value, true)
}

// Name contains playlist_values' stripped storage value. The length constraint
// is checked on the original name, and a whitespace-only name remains valid.
// Entries are strings, not UUID fields: preserve their spelling and duplicates.
// Invalid bodies are delegated unchanged for Python's detailed response.
func parsePlaylistInput(raw []byte) (playlistInput, error) {
	input := playlistInput{Kind: "SMART", SortBy: "title", Entries: []string{}, Limit: 100}
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return input, errors.New("invalid playlist body")
	}
	for key, value := range fields {
		var err error
		switch key {
		case "name":
			text, ok := value.(string)
			if !ok || utf8.RuneCountInString(text) < 1 || utf8.RuneCountInString(text) > 200 {
				err = errors.New("invalid playlist name")
			} else {
				input.Name = documentStrip(text)
			}
		case "kind":
			if value != "SMART" && value != "STATIC" {
				err = errors.New("invalid playlist kind")
			} else {
				input.Kind = value.(string)
			}
		case "entries":
			rows, ok := value.([]any)
			if !ok || len(rows) > 5000 {
				return input, errors.New("invalid playlist entries")
			}
			input.Entries = make([]string, len(rows))
			for i, row := range rows {
				if input.Entries[i], ok = row.(string); !ok {
					return input, errors.New("invalid playlist entry")
				}
			}
		case "rule":
			if value != nil {
				input.Rule, err = normalizedRuleDocument(value)
				if err == nil {
					// Any-valued rule scalars use Python's decoded float values,
					// including rounding and underflow. Non-finite values must
					// use fallback rather than gain different PostgreSQL behavior.
					var canonical string
					canonical, err = pythonCompactJSON(input.Rule)
					if err == nil {
						err = tracksDecode([]byte(canonical), &input.Rule)
					}
				}
			}
		case "sort_by":
			switch value {
			case "title", "artist", "album", "year", "added_at", "play_count", "total_play_count":
				input.SortBy = value.(string)
			default:
				err = errors.New("invalid playlist sort")
			}
		case "limit":
			number, parseErr := playlistInteger(value)
			if parseErr != nil || !number.IsInt64() || number.Int64() < 1 || number.Int64() > 5000 {
				err = errors.New("invalid playlist limit")
			} else {
				input.Limit = int(number.Int64())
			}
		case "expected_version":
			if value != nil {
				input.Version, err = playlistInteger(value)
				if err == nil && input.Version.Sign() < 1 {
					err = errors.New("invalid playlist version")
				}
			}
		default:
			err = fmt.Errorf("unknown playlist field %s", key)
		}
		if err != nil {
			return input, err
		}
	}
	if _, exists := fields["name"]; !exists {
		return input, errors.New("missing playlist name")
	}
	if input.Kind == "SMART" && (input.Rule == nil || len(input.Entries) != 0) || input.Kind == "STATIC" && input.Rule != nil {
		return input, errors.New("playlist rule and entries do not match kind")
	}
	return input, nil
}
