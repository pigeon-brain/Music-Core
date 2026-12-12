package main

// Match core.scanner.extract over original text arrays, with explicit corrections
// for MP4 MusicBrainz freeform aliases and finite JSON numbers. Technical values
// come from the independently validated audio probe; raw never supplies them.
import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"path"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var scanLocalIntegerText = regexp.MustCompile(`^[+-]?[0-9](?:_?[0-9])*$`)
var scanLocalFloatText = regexp.MustCompile(`^[+-]?(?:[0-9](?:_?[0-9])*(?:\.(?:[0-9](?:_?[0-9])*)?)?|\.[0-9](?:_?[0-9])*)(?:[eE][+-]?[0-9](?:_?[0-9])*)?$`)
var scanLocalR128Text = regexp.MustCompile(`^[+-]?[0-9]+$`)
var scanLocalR128Keys = []string{"r128_track_gain", "r128_album_gain"}
var scanLocalMusicBrainzReleaseKeys = map[string]bool{
	"musicbrainz_albumid": true, "musicbrainz album id": true, "txxx:musicbrainz album id": true,
	"----:com.apple.itunes:musicbrainz album id": true, "----:com.apple.itunes:musicbrainz_albumid": true,
}

func scanLocalR128Gain(values []string) (int64, bool) {
	if len(values) != 1 || len(values[0]) > 6 || !scanLocalR128Text.MatchString(values[0]) {
		return 0, false
	}
	gain, err := strconv.ParseInt(values[0], 10, 16)
	return gain, err == nil
}

func scanLocalTagNumber(value string, integer bool) any {
	if integer {
		value, _, _ = strings.Cut(value, "/")
	}
	// Python int/float accept Unicode decimal digits, whitespace and underscores,
	// but do not accept compatibility numerals such as superscripts or hex floats.
	value = lyricsDigits(strings.TrimFunc(value, unicode.IsSpace))
	if integer {
		if !scanLocalIntegerText.MatchString(value) {
			return nil
		}
		value = strings.ReplaceAll(value, "_", "")
		if len(strings.TrimLeft(value, "+-")) > 4300 {
			return nil // CPython's default decimal integer conversion limit.
		}
		number, ok := new(big.Int).SetString(value, 10)
		if !ok {
			return nil
		}
		return json.Number(number.String())
	}
	if !scanLocalFloatText.MatchString(value) {
		return nil
	}
	value = strings.ReplaceAll(value, "_", "")
	number, err := strconv.ParseFloat(value, 64)
	if math.IsNaN(number) || math.IsInf(number, 0) || err != nil && number != 0 {
		return nil
	}
	// Python permits underflow to zero. Nonfinite values cannot be published as
	// canonical JSON; unlike legacy float('inf'), these become missing numbers.
	return number
}

func scanLocalNormalize(relative, rootName string, raw *scanLocalRawTags, technical map[string]any) (map[string]any, error) {
	if raw == nil || technical == nil || relative == "" || !utf8.ValidString(relative) || strings.ContainsRune(relative, 0) || path.IsAbs(relative) || path.Clean(relative) != relative || relative == "." || relative == ".." || strings.HasPrefix(relative, "../") {
		return nil, errLyricsEmbeddedMalformed
	}
	for _, key := range []string{"duration", "sample_rate", "bit_depth", "channels", "bitrate", "codec"} {
		if _, exists := technical[key]; !exists {
			return nil, fmt.Errorf("local metadata technical field missing: %s", key)
		}
	}
	lookup := make(map[string][]string, len(raw.values))
	releaseIDs := []string{}
	for key, values := range raw.values {
		folded := normalized(key)
		// Conflicting aliases are evidence of ambiguity, not a reason to
		// discard the track or silently prefer a single MusicBrainz ID.
		if scanLocalMusicBrainzReleaseKeys[folded] {
			releaseIDs = append(releaseIDs, values...)
			continue
		}
		// Raw parsers return maps without insertion order. Python's dict last wins
		// cannot be recovered for differing normalized aliases: fail explicitly.
		if previous, exists := lookup[folded]; exists && !reflect.DeepEqual(previous, values) {
			return nil, fmt.Errorf("local metadata ambiguous normalized tag key: %q", folded)
		}
		lookup[folded] = values
	}
	sort.Strings(releaseIDs)
	get := func(keys ...string) []string {
		for _, key := range keys {
			if values, exists := lookup[normalized(key)]; exists {
				return append([]string{}, values...)
			}
		}
		return []string{}
	}
	first := func(keys ...string) any {
		values := get(keys...)
		if len(values) == 0 {
			return nil
		}
		return values[0]
	}
	number := func(integer bool, keys ...string) any {
		value := first(keys...)
		if value == nil {
			return nil
		}
		return scanLocalTagNumber(value.(string), integer)
	}
	basename := path.Base(relative)
	ext := path.Ext(basename)
	if ext == "." || ext == basename {
		ext = "" // pathlib treats leading-dot names and trailing dots as no suffix.
	}
	title := first("title", "TIT2", "©nam")
	if title == nil || title == "" {
		title = strings.TrimSuffix(basename, ext)
	}
	album := first("album", "TALB", "©alb")
	if album == nil || album == "" {
		parent := path.Dir(relative)
		album = rootName
		if parent != "." {
			album = path.Base(parent)
		}
	}
	var year any
	if value := first("date", "year", "TDRC", "TYER", "©day"); value != nil && value != "" {
		year = scanLocalTagNumber(lyricsBound(value.(string), 4), true)
	}
	result := map[string]any{
		"title": title, "album": album,
		"artist":       get("artist", "TPE1", "©ART"),
		"album_artist": get("albumartist", "album artist", "TPE2", "aART"),
		"genre":        get("genre", "TCON", "©gen"),
		"composer":     get("composer", "TCOM", "©wrt"),
		"label":        get("label", "organization", "TPUB"),
		"year":         year,
		"track_number": number(true, "tracknumber", "TRCK"),
		"disc_number":  number(true, "discnumber", "TPOS"),
		"bpm":          number(false, "bpm", "TBPM"),
		"duration":     technical["duration"], "sample_rate": technical["sample_rate"],
		"bit_depth": technical["bit_depth"], "channels": technical["channels"],
		"bitrate": technical["bitrate"], "codec": technical["codec"],
		"musicbrainz_recording_id": get("musicbrainz_trackid", "TXXX:MusicBrainz Track Id", "----:com.apple.iTunes:MusicBrainz Track Id", "----:com.apple.iTunes:MUSICBRAINZ_TRACKID"),
		"musicbrainz_release_id":   releaseIDs,
		"isrc":                     get("isrc", "TSRC", "----:com.apple.iTunes:ISRC"),
		"replaygain_track_gain":    first("replaygain_track_gain", "TXXX:replaygain_track_gain", "----:com.apple.iTunes:replaygain_track_gain"),
		"replaygain_album_gain":    first("replaygain_album_gain", "TXXX:replaygain_album_gain", "----:com.apple.iTunes:replaygain_album_gain"),
		"has_embedded_art":         raw.hasArt,
	}
	for _, kind := range []string{"track", "album"} {
		key := "replaygain_" + kind + "_peak"
		if value := first(key, "TXXX:"+key, "----:com.apple.iTunes:"+key); value != nil {
			result[key] = value
		}
	}
	for _, key := range scanLocalR128Keys {
		if gain, ok := scanLocalR128Gain(lookup[key]); ok {
			result[key] = gain
		}
	}
	return result, nil
}
