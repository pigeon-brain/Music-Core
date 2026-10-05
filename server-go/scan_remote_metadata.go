package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// Source: core/remote_scan.py metadata/text/number. Inputs decoded by tracksDecode
// retain JSON integer/float types; converting through float64 would change raw
// metadata and its revision. Unpaired surrogates must be rejected at the decoder
// boundary with documentJSONUnicode, before encoding/json replaces them.
// Casing/search repr reuse existing Go Unicode helpers. The fixture interpreter
// is Unicode 15.1; characters assigned only in Go's Unicode 17 tables are outside
// the verified text compatibility range (e.g. U+1C8A upper/repr differs).
func scanRemoteText(value any, fallback string) string {
	text, ok := value.(string)
	if !ok {
		return fallback
	}
	// Python slices Unicode code points, including supplementary characters.
	if utf8.RuneCountInString(text) > 8192 {
		return string([]rune(text)[:8192])
	}
	return text
}

func scanRemoteNumber(value any) (any, error) {
	switch v := value.(type) {
	case int:
		return scanRemoteNumber(json.Number(strconv.Itoa(v)))
	case int64:
		return scanRemoteNumber(json.Number(strconv.FormatInt(v, 10)))
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil, nil
		}
		return playbackFloatNumber(v), nil
	case json.Number:
		if !json.Valid([]byte(v)) {
			return nil, errors.New("unsupported remote scan numeric value")
		}
		if !strings.ContainsAny(string(v), ".eE") {
			integer, ok := new(big.Int).SetString(string(v), 10)
			if !ok || len(strings.TrimPrefix(string(v), "-")) > 4300 {
				return nil, errors.New("unsupported remote scan integer")
			}
			// Python math.isfinite first converts an int to binary64. An int
			// too large for that conversion raises OverflowError, even if negative.
			finite, _ := strconv.ParseFloat(integer.String(), 64)
			if math.IsInf(finite, 0) {
				return nil, errors.New("remote scan integer exceeds Python finite range")
			}
			if integer.Sign() < 0 {
				return nil, nil
			}
			return json.Number(integer.String()), nil
		}
		finite, err := v.Float64()
		if math.IsInf(finite, 0) || math.IsNaN(finite) || finite < 0 {
			return nil, nil
		}
		if err != nil {
			return nil, errors.New("unsupported remote scan float")
		}
		return playbackFloatNumber(finite), nil
	default:
		// Python's type(value) check excludes booleans and numeric strings.
		return nil, nil
	}
}

func scanRemoteMetadata(song map[string]any) (tags, raw map[string]any, skip bool, err error) {
	id, ok := song["id"].(string)
	if !ok || utf8.RuneCountInString(id) < 1 || utf8.RuneCountInString(id) > 500 {
		return nil, nil, false, errors.New("서버가 유효하지 않은 곡 ID를 반환했습니다.")
	}
	if tracksTruth(song["isDir"]) || tracksTruth(song["isVideo"]) {
		return nil, nil, true, nil
	}
	names := func(plural, singular string) []string {
		values := []string{}
		if items, ok := song[plural].([]any); ok {
			for _, item := range items[:min(len(items), 100)] {
				if fields, ok := item.(map[string]any); ok {
					if name := scanRemoteText(fields["name"], ""); name != "" {
						values = append(values, name)
					}
				}
			}
		}
		if len(values) == 0 {
			if name := scanRemoteText(song[singular], ""); name != "" {
				values = append(values, name)
			}
		}
		return values
	}
	tags = map[string]any{
		"title": scanRemoteText(song["title"], id), "album": scanRemoteText(song["album"], "알 수 없는 앨범"),
		"artist": names("artists", "artist"), "album_artist": names("albumArtists", "albumArtist"),
		"genre": names("genres", "genre"), "composer": []string{}, "label": []string{},
		"codec":                    cases.Upper(language.Und).String(scanRemoteText(song["suffix"], "")),
		"musicbrainz_recording_id": []string{}, "musicbrainz_release_id": []string{},
		"has_embedded_art": tracksTruth(song["coverArt"]),
	}
	for _, field := range [][2]string{{"duration", "duration"}, {"samplingRate", "sample_rate"},
		{"channelCount", "channels"}, {"bitDepth", "bit_depth"}, {"year", "year"},
		{"track", "track_number"}, {"discNumber", "disc_number"}, {"bitRate", "bitrate"}} {
		tags[field[1]], err = scanRemoteNumber(song[field[0]])
		if err != nil {
			return nil, nil, false, err
		}
	}
	bitrate, ok := tags["bitrate"].(json.Number)
	if !ok || !tracksTruth(bitrate) {
		tags["bitrate"] = json.Number("0")
	} else if strings.ContainsAny(string(bitrate), ".eE") {
		value, _ := bitrate.Float64()
		value *= 1000
		if math.IsInf(value, 0) {
			// metadata() can produce Infinity here; retain it so the JSON
			// staging boundary aborts rather than silently saving a different tag.
			tags["bitrate"] = value
		} else {
			tags["bitrate"] = playbackFloatNumber(value)
		}
	} else {
		integer, _ := new(big.Int).SetString(string(bitrate), 10)
		tags["bitrate"] = json.Number(integer.Mul(integer, big.NewInt(1000)).String())
	}
	raw = map[string]any{"ARTISTS": tags["artist"], "ALBUMARTISTS": tags["album_artist"]}
	for _, field := range [][2]string{{"artists", "musicbrainz_artistid"}, {"albumArtists", "musicbrainz_albumartistid"}} {
		items, ok := song[field[0]].([]any)
		if !ok || len(items) == 0 {
			continue
		}
		ids := make([]string, 0, len(items))
		for _, item := range items {
			value, ok := item.(map[string]any)
			if !ok || scanRemoteText(value["musicBrainzId"], "") == "" {
				ids = nil
				break
			}
			// Python checks truncated text, but saves the original full ID.
			ids = append(ids, value["musicBrainzId"].(string))
		}
		if ids != nil {
			raw[field[1]] = ids
		}
	}
	public := make(map[string]any, len(song))
	for key, value := range song {
		switch key {
		case "starred", "userRating", "averageRating", "playCount", "played", "bookmarkPosition":
			continue
		}
		public[key] = value
	}
	raw["opensubsonic"] = public
	return tags, raw, false, nil
}

// Python's default json.dumps separators include spaces after ':' and ','.
// Reuse the already verified sorted, Unicode/number preserving serializer and
// add only those spaces outside strings. Key order does not affect byte length.
// Nonfinite raw values, invalid UTF-8/unpaired surrogates and >4300-digit JSON
// integers are unsupported; callers must abort staging rather than rewrite them.
func scanRemoteJSON(value any) (string, error) {
	compact, err := offlineManifestJSON(value)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	inString, escaped := false, false
	for _, c := range compact {
		out.WriteRune(c)
		if inString {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
		} else if c == '"' {
			inString = true
		} else if c == ',' || c == ':' {
			out.WriteByte(' ')
		}
	}
	return out.String(), nil
}

func scanRemoteSongBytes(song map[string]any) (int, error) {
	raw, err := scanRemoteJSON(song)
	if err != nil {
		return 0, err
	}
	return len(raw), nil
}

func scanRemoteRevision(library, external string, raw map[string]any) (string, error) {
	serialized, err := scanRemoteJSON([]any{library, external, raw})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(serialized))
	return hex.EncodeToString(digest[:]), nil
}

// Python metadata() creates tags in this insertion order. Search text includes
// Python str(list), None and bool spellings; sorting a Go map changes that index.
func scanRemoteSearchText(tags map[string]any) (string, error) {
	fields := []string{"title", "album", "artist", "album_artist", "genre", "composer", "label",
		"codec", "duration", "sample_rate", "channels", "bit_depth", "bitrate", "year",
		"track_number", "disc_number", "musicbrainz_recording_id", "musicbrainz_release_id", "has_embedded_art"}
	parts := make([]string, len(fields))
	for i, field := range fields {
		value, exists := tags[field]
		if !exists {
			return "", errors.New("remote scan search metadata is incomplete")
		}
		var err error
		parts[i], err = discoveryRuleString(value, false)
		if err != nil {
			return "", err
		}
	}
	return normalized(strings.Join(parts, " ")), nil
}
