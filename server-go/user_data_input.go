package main

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type tagsInput struct {
	Values  map[string][]string
	Version int64
}
type historyInput struct {
	Event, Asset, User, Source, Session, Stamp string
	Seconds                                    float64
}

func parseTagsInput(raw []byte) (tagsInput, error) {
	input := tagsInput{}
	var fields map[string]any
	if err := tracksDecode(raw, &fields); err != nil || len(fields) != 2 {
		return input, errors.New("invalid tags input")
	}
	number, err := tracksInteger(fields["expected_version"], true)
	if err != nil || !number.IsInt64() || number.Sign() < 0 {
		return input, errors.New("invalid tags version")
	}
	input.Version = number.Int64()
	values, ok := fields["values"].(map[string]any)
	if !ok || len(values) > 50 {
		return input, errors.New("invalid tags fields")
	}
	input.Values = make(map[string][]string, len(values))
	for key, value := range values {
		if !tracksCustomField("user." + key) {
			return input, errors.New("invalid tags key")
		}
		items, ok := value.([]any)
		if !ok || len(items) > 50 {
			return input, errors.New("invalid tags values")
		}
		texts := make([]string, len(items))
		for i, item := range items {
			text, ok := item.(string)
			if !ok || utf8.RuneCountInString(text) > 200 || strings.TrimFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }) == "" {
				return input, errors.New("invalid tag text")
			}
			texts[i] = text
		}
		input.Values[key] = texts
	}
	return input, nil
}

func parseHistoryInput(raw []byte, offline bool, now time.Time) (historyInput, error) {
	input := historyInput{}
	if offline {
		input.Source = "android-offline-v2"
	}
	var fields map[string]any
	if err := tracksDecode(raw, &fields); err != nil || fields == nil {
		return input, errors.New("invalid history input")
	}
	for key, value := range fields {
		switch key {
		case "event_id", "asset_id", "user_id", "source", "session_id":
			text, ok := value.(string)
			if !ok {
				return input, errors.New("invalid history text")
			}
			if key != "asset_id" && key != "event_id" && (utf8.RuneCountInString(text) < 1 || utf8.RuneCountInString(text) > 100) {
				return input, errors.New("invalid history length")
			}
			switch key {
			case "event_id":
				var err error
				input.Event, err = tracksUUID(text)
				if err != nil {
					return input, err
				}
			case "asset_id":
				input.Asset = text
			case "user_id":
				if !offline {
					return input, errors.New("unknown history user")
				}
				input.User = text
			case "source":
				input.Source = text
			case "session_id":
				input.Session = text
			}
		case "listened_seconds":
			var text string
			switch value := value.(type) {
			case json.Number:
				text = string(value)
			case string:
				text = strings.TrimSpace(value)
			case bool:
				text = "0"
				if value {
					text = "1"
				}
			default:
				return input, errors.New("invalid history seconds")
			}
			var err error
			input.Seconds, err = strconv.ParseFloat(text, 64)
			if err != nil || input.Seconds <= 0 || input.Seconds > 86400 || math.IsNaN(input.Seconds) {
				return input, errors.New("invalid history seconds")
			}
		case "played_at":
			text, ok := value.(string)
			if !ok {
				return input, errors.New("unsupported history timestamp")
			}
			stamp, err := time.Parse(time.RFC3339Nano, text)
			if err != nil {
				return input, err
			}
			_, offset := stamp.Zone()
			stamp = stamp.UTC().Truncate(time.Microsecond)
			if offset <= -86400 || offset >= 86400 || stamp.Year() < 1 || stamp.Year() > 9999 || stamp.After(now) {
				return input, errors.New("invalid history time")
			}
			input.Stamp = stamp.Format("2006-01-02T15:04:05+00:00")
			if stamp.Nanosecond() != 0 {
				input.Stamp = stamp.Format("2006-01-02T15:04:05.000000+00:00")
			}
		default:
			return input, errors.New("unknown history field")
		}
	}
	for _, key := range []string{"event_id", "asset_id", "session_id", "played_at", "listened_seconds"} {
		if _, exists := fields[key]; !exists {
			return input, errors.New("missing history field")
		}
	}
	if input.Source == "" || offline && (input.User == "" || input.Source != "android-offline-v2" && input.Source != "desktop-offline-v2") {
		return input, errors.New("invalid history source or user")
	}
	return input, nil
}
