package main

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Remote scans call core.artists.index_asset without resolution or force. In
// particular, structured ARTISTS boundaries are literal, even when a name
// contains feat., commas or ampersands. Aliases live in track_artists, not in a
// separate alias table. Reconciliation and local scanner evidence lookup are
// different entry points and are deliberately not invoked by remote scans.
const scanArtistIndexVersion = 5
const scanExtraArtistTagVersion = 1
const scanArtistTagBackfillVersion = 2

var scanArtistSlotTagKeys = []string{
	"artists", "txxx:artists", "----:com.apple.itunes:artists", "artist", "tpe1", "©art",
	"albumartists", "txxx:albumartists", "----:com.apple.itunes:albumartists", "albumartist", "album artist", "tpe2", "aart",
	"composer", "tcom", "©wrt",
	"musicbrainz_artistid", "txxx:musicbrainz artist id", "----:com.apple.itunes:musicbrainz artist id",
	"musicbrainz_albumartistid", "txxx:musicbrainz album artist id", "----:com.apple.itunes:musicbrainz album artist id",
	"musicbrainz_composerid", "txxx:musicbrainz composer id", "----:com.apple.itunes:musicbrainz composer id",
}

const scanArtistSlotWhitespace = "\t\n\v\f\r\x1c\x1d\x1e\x1f \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

// Use the names stored by the local metadata readers for Vorbis, ID3 and MP4.
var scanExtraArtistTags = []struct {
	role string
	keys []string
}{
	{"lyricist", []string{"lyricist", "text", "----:com.apple.itunes:lyricist"}},
	{"remixer", []string{"remixer", "tpe4", "----:com.apple.itunes:remixer"}},
	{"conductor", []string{"conductor", "tpe3", "----:com.apple.itunes:conductor"}},
}

var scanExtraArtistTagKeys = func() []string {
	var keys []string
	for _, tag := range scanExtraArtistTags {
		keys = append(keys, tag.keys...)
	}
	return keys
}()

type scanArtistIndexRow struct {
	SourceHash  string
	Values      map[string]any
	FileCredits map[string]any
	Override    any
	Version     int
}

const scanArtistWhitespace = `[\x09-\x0d\x1c-\x20\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]`

// Python re.I also treats dotted/dotless I as i; RE2's SimpleFold does not.
var scanArtistExplicit = regexp.MustCompile(`(?i)^(?:[;；]` + scanArtistWhitespace + `+|、` + scanArtistWhitespace + `*|` + scanArtistWhitespace + `+(?:(?:feat|ft)\.` + scanArtistWhitespace + `*|(?:feat|ft|featur[iİı]ng)` + scanArtistWhitespace + `+))`)

func scanArtistStrings(value any) []any {
	return scanArtistTextValues(value, false)
}

func scanArtistTextValues(value any, keepSlots bool) []any {
	values, ok := value.([]any)
	if !ok {
		if v, stringsOK := value.([]string); stringsOK {
			values = make([]any, len(v))
			for i, s := range v {
				values[i] = s
			}
		} else {
			values = []any{value}
		}
	}
	result := []any{}
	for _, item := range values {
		s, _ := item.(string)
		s = documentStrip(s)
		if s != "" || keepSlots {
			result = append(result, s)
		}
	}
	return result
}

func scanArtistSplit(name string) []string {
	brackets := map[rune]rune{'(': ')', '[': ']', '｛': '｝', '（': '）', '［': '］', '{': '}', '「': '」', '『': '』', '【': '】', '〈': '〉', '《': '》'}
	closing := map[rune]bool{}
	for _, c := range brackets {
		closing[c] = true
	}
	stack := []rune{}
	cuts := [][2]int{}
	for i, r := range name {
		// range still visits bytes inside a separator; ignore those positions.
		if len(cuts) > 0 && i < cuts[len(cuts)-1][1] {
			continue
		}
		if c, ok := brackets[r]; ok {
			stack = append(stack, c)
		} else if closing[r] {
			if len(stack) == 0 || stack[len(stack)-1] != r {
				return []string{name}
			}
			stack = stack[:len(stack)-1]
		} else if len(stack) == 0 {
			if match := scanArtistExplicit.FindStringIndex(name[i:]); match != nil {
				cuts = append(cuts, [2]int{i, i + match[1]})
			}
		}
	}
	if len(stack) > 0 {
		return []string{name}
	}
	values := []string{}
	start := 0
	for _, cut := range cuts {
		values = append(values, documentStrip(name[start:cut[0]]))
		start = cut[1]
	}
	values = append(values, documentStrip(name[start:]))
	for _, value := range values {
		if value == "" {
			return []string{name}
		}
	}
	return values
}

// Python UUID accepts compact, brace/URN and noncanonical hyphen layouts.
// MusicBrainz parsing uses UUID directly, rather than the stricter API UUID.
func scanArtistMBID(value any) any {
	s, ok := value.(string)
	if !ok {
		return nil
	}
	s = documentStrip(s)
	s = strings.ReplaceAll(strings.ReplaceAll(s, "urn:", ""), "uuid:", "")
	s = strings.Trim(s, "{}")
	s = strings.ReplaceAll(s, "-", "")
	if len(s) != 32 {
		return nil
	}
	bytes, err := hex.DecodeString(s)
	if err != nil {
		return nil
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:])
}

func scanArtistIdentity(name string, mbid any) string {
	key := "name:" + normalized(documentStrip(name))
	if ident, ok := mbid.(string); ok && ident != "" {
		key = "mbid:" + ident
	}
	namespace, _ := hex.DecodeString("6ba7b8119dad11d180b400c04fd430c8")
	hash := sha1.New()
	hash.Write(namespace)
	hash.Write([]byte("music-core:artist:" + key))
	digest := hash.Sum(nil)[:16]
	digest[6] = (digest[6] & 15) | 0x50
	digest[8] = (digest[8] & 63) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", digest[:4], digest[4:6], digest[6:8], digest[8:10], digest[10:])
}

func scanArtistHasIDMismatch(issues []any, role string) bool {
	return slices.Contains(issues, any(role+":mbid_mismatch"))
}

func scanParseArtists(tags, raw map[string]any, policies ...artistNamePolicy) ([]any, []any, error) {
	var policy artistNamePolicy
	if len(policies) > 0 {
		policy = policies[0]
	}
	lookup := map[string][]any{}
	for key, value := range raw {
		key = normalized(key)
		parsed := scanArtistTextValues(value, true)
		if previous, ok := lookup[key]; ok && !reflect.DeepEqual(previous, parsed) {
			names := scanArtistStrings(parsed)
			if !reflect.DeepEqual(scanArtistStrings(previous), names) {
				return nil, nil, errors.New("ambiguous normalized artist raw-tag keys")
			}
			// Equivalent spellings with different empty slots can supply names,
			// but their positional relationship to IDs is ambiguous.
			parsed = append(names, "")
		}
		lookup[key] = parsed
	}
	get := func(keys ...string) []any {
		for _, key := range keys {
			if v := lookup[normalized(key)]; slices.ContainsFunc(v, func(slot any) bool { return slot != "" }) {
				return v
			}
		}
		return []any{}
	}
	names := func(field string, multi, single []string) ([]any, string) {
		if v := get(multi...); len(v) > 0 {
			return v, "artists_tag"
		}
		v := get(single...)
		if len(v) == 0 {
			v = scanArtistStrings(tags[field])
		}
		return v, "artist_tag"
	}
	ids := func(field, title string) []any {
		for _, key := range []string{"musicbrainz_" + field, "TXXX:MusicBrainz " + title + " Id", "----:com.apple.iTunes:MusicBrainz " + title + " Id"} {
			if values := lookup[normalized(key)]; len(values) > 0 {
				return values
			}
		}
		return nil
	}
	type spec struct {
		role        string
		values      []any
		source      string
		identifiers []any
	}
	primary, ps := names("artist", []string{"artists", "TXXX:ARTISTS", "----:com.apple.iTunes:ARTISTS"}, []string{"artist", "TPE1", "©ART"})
	album, as := names("album_artist", []string{"albumartists", "TXXX:ALBUMARTISTS", "----:com.apple.iTunes:ALBUMARTISTS"}, []string{"albumartist", "album artist", "TPE2", "aART"})
	composer := get("composer", "TCOM", "©wrt")
	if len(composer) == 0 {
		composer = scanArtistStrings(tags["composer"])
	}
	specs := []spec{{"primary", primary, ps, ids("artistid", "Artist")}, {"album", album, as, ids("albumartistid", "Album Artist")}, {"featured", get("featuredartist", "featured artist", "guestartist", "TXXX:FEATUREDARTIST"), "featured_tag", []any{}}, {"composer", composer, "composer_tag", ids("composerid", "Composer")}}
	for _, role := range scanExtraArtistTags {
		// Each value is a credited name, including names that contain joiners.
		specs = append(specs, spec{role: role.role, values: get(role.keys...), source: "artists_tag"})
	}
	credits, issues := []any{}, []any{}
	for _, spec := range specs {
		// Remove placeholders only for display, after marking the alignment
		// ambiguous. Compacting both arrays first can pair unrelated people.
		hasNameGap := slices.Contains(spec.values, any(""))
		values := spec.values
		if hasNameGap {
			values = scanArtistStrings(values)
		}
		aligned := !hasNameGap && len(values) == len(spec.identifiers)
		for _, id := range spec.identifiers {
			aligned = aligned && scanArtistMBID(id) != nil
		}
		if spec.source != "artists_tag" && !(aligned && len(spec.identifiers) > 0) {
			parts := []any{}
			for _, name := range values {
				if len(spec.identifiers) == 0 && policy.literal(name.(string)) {
					parts = append(parts, name)
					continue
				}
				for _, part := range scanArtistSplit(name.(string)) {
					parts = append(parts, part)
				}
			}
			values = parts
		}
		aligned = !hasNameGap && len(values) == len(spec.identifiers)
		for _, id := range spec.identifiers {
			aligned = aligned && scanArtistMBID(id) != nil
		}
		if len(spec.identifiers) > 0 && !aligned {
			issues = append(issues, spec.role+":mbid_mismatch")
		}
		for position, name := range values {
			var ident any
			if aligned {
				ident = scanArtistMBID(spec.identifiers[position])
			}
			credits = append(credits, map[string]any{"name": name, "role": spec.role, "position": position, "musicbrainz_id": ident, "source": spec.source})
		}
	}
	identified := map[string]map[string]bool{}
	for _, value := range credits {
		c := value.(map[string]any)
		if id, ok := c["musicbrainz_id"].(string); ok {
			key := normalized(c["name"].(string))
			if identified[key] == nil {
				identified[key] = map[string]bool{}
			}
			identified[key][id] = true
		}
	}
	for _, value := range credits {
		c := value.(map[string]any)
		same := identified[normalized(c["name"].(string))]
		if c["musicbrainz_id"] == nil && len(same) == 1 && !scanArtistHasIDMismatch(issues, c["role"].(string)) {
			for id := range same {
				c["musicbrainz_id"] = id
			}
		}
	}
	return credits, issues, nil
}

func scanArtistSourceHash(tags, raw map[string]any, evidence any) (string, error) {
	input := []any{scanArtistIndexVersion, tags, raw, evidence}
	// Rebuild old indexes only where the new parser can change file credits.
	for key := range raw {
		if slices.Contains(scanExtraArtistTagKeys, strings.ToLower(key)) {
			input = append(input, scanExtraArtistTagVersion)
			break
		}
	}
	for key, value := range raw {
		if slices.Contains(scanArtistSlotTagKeys, normalized(key)) && slices.Contains(scanArtistTextValues(value, true), any("")) {
			input = append(input, "artist-credit-slots-v1")
			break
		}
	}
	return scanArtistHash(input)
}

// Keep the exact Python hash contract (default separators, ensure_ascii=False).
func scanArtistHash(value any) (string, error) {
	v, err := offlineManifestValue(value)
	if err != nil {
		return "", err
	}
	compact, err := playbackCompactJSON(v)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	quoted, escaped := false, false
	for _, r := range compact {
		out.WriteRune(r)
		if quoted {
			if escaped {
				escaped = false
			} else if r == '\\' {
				escaped = true
			} else if r == '"' {
				quoted = false
			}
		} else if r == '"' {
			quoted = true
		} else if r == ',' || r == ':' {
			out.WriteByte(' ')
		}
	}
	digest := sha256.Sum256([]byte(out.String()))
	return hex.EncodeToString(digest[:]), nil
}

func scanArtistCopy(value any) any {
	switch v := value.(type) {
	case map[string]any:
		if v == nil {
			return map[string]any(nil)
		}
		out := map[string]any{}
		for k, item := range v {
			out[k] = scanArtistCopy(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = scanArtistCopy(item)
		}
		return out
	default:
		return value
	}
}

func scanBuildArtistIndex(tags, raw map[string]any, old *scanArtistIndexRow, policies ...artistNamePolicy) (*scanArtistIndexRow, bool, error) {
	metadataHash, err := scanArtistHash([]any{tags, raw})
	if err != nil {
		return nil, false, err
	}
	var evidence any
	if old != nil && old.FileCredits != nil {
		if saved, ok := old.FileCredits["evidence"].(map[string]any); ok && len(saved) > 0 && saved["source_hash"] == metadataHash {
			evidence = scanArtistCopy(saved)
		}
	}
	hash, err := scanArtistSourceHash(tags, raw, evidence)
	if err != nil {
		return nil, false, err
	}
	if old != nil && old.SourceHash == hash {
		return old, false, nil
	}
	credits, issues, err := scanParseArtists(tags, raw, policies...)
	if err != nil {
		return nil, false, err
	}
	fileCredits := map[string]any{"credits": scanArtistCopy(credits), "issues": scanArtistCopy(issues)}
	var override any
	version := 1
	if old != nil {
		override = old.Override
		version = old.Version + 1
	}
	if evidence != nil {
		fileCredits["evidence"] = scanArtistCopy(evidence)
	}
	if override != nil {
		chosen, ok := override.([]any)
		if !ok {
			return nil, false, errors.New("invalid stored artist override")
		}
		credits = []any{}
		positions := map[string]int{}
		issues = []any{}
		for _, item := range chosen {
			v, ok := scanArtistCopy(item).(map[string]any)
			if !ok {
				return nil, false, errors.New("invalid stored artist override credit")
			}
			role, ok := v["role"].(string)
			if !ok {
				return nil, false, errors.New("invalid artist credit role")
			}
			v["position"] = positions[role]
			v["source"] = "manual"
			positions[role]++
			credits = append(credits, v)
		}
	} else if evidence != nil {
		external, ok := evidence.(map[string]any)["credits"].([]any)
		if !ok {
			return nil, false, errors.New("invalid stored artist evidence credits")
		}
		roles := map[string]bool{}
		for _, item := range external {
			c, ok := item.(map[string]any)
			if !ok {
				return nil, false, errors.New("invalid stored artist evidence credit")
			}
			role, ok := c["role"].(string)
			if !ok {
				return nil, false, errors.New("invalid stored artist evidence role")
			}
			roles[role] = true
		}
		combined := []any{}
		for _, item := range credits {
			if !roles[item.(map[string]any)["role"].(string)] {
				combined = append(combined, item)
			}
		}
		combined = append(combined, scanArtistCopy(external).([]any)...)
		positions := map[string]int{}
		for _, item := range combined {
			c := item.(map[string]any)
			role := c["role"].(string)
			c["position"] = positions[role]
			positions[role]++
		}
		credits = combined
	}
	for _, item := range credits {
		c := item.(map[string]any)
		name, ok := c["name"].(string)
		if !ok {
			return nil, false, errors.New("invalid artist credit name")
		}
		c["id"] = scanArtistIdentity(name, c["musicbrainz_id"])
	}
	values := map[string]any{"artist_credits": credits, "artist_credit_issues": issues, "artist_display": scanArtistStrings(tags["artist"]), "album_artist_display": scanArtistStrings(tags["album_artist"])}
	for field, roles := range map[string]map[string]bool{"artist": {"primary": true, "featured": true}, "album_artist": {"album": true}, "composer": {"composer": true}} {
		names, ids, seen := []any{}, []any{}, map[string]bool{}
		for _, item := range credits {
			c := item.(map[string]any)
			id := c["id"].(string)
			if roles[c["role"].(string)] && !seen[id] {
				seen[id] = true
				names = append(names, c["name"])
				ids = append(ids, id)
			}
		}
		values[field] = names
		values[field+"_ids"] = ids
	}
	if evidence != nil {
		values["artist_evidence"] = scanArtistCopy(evidence.(map[string]any)["evidence"])
	}
	return &scanArtistIndexRow{hash, values, fileCredits, override, version}, true, nil
}

// The caller owns transaction commit, catalog projection and revision refresh.
// Lock the existing index so a simultaneous manual edit cannot be overwritten.
func scanIndexArtists(ctx context.Context, tx pgx.Tx, assetID, libraryID string, tags, raw map[string]any, policies ...artistNamePolicy) error {
	var releaseTrackID string
	if err := tx.QueryRow(ctx, `SELECT release_track_id FROM file_assets WHERE id=$1 AND library_id=$2`, assetID, libraryID).Scan(&releaseTrackID); err != nil {
		return err
	}
	return scanIndexTrackArtists(ctx, tx, assetID, releaseTrackID, false, tags, raw, policies...)
}

// newAsset is only true for a file inserted by this transaction. Its track ID
// is already known and there can be no saved index or credits to replace.
func scanIndexTrackArtists(ctx context.Context, tx pgx.Tx, assetID, releaseTrackID string, newAsset bool, tags, raw map[string]any, policies ...artistNamePolicy) error {
	var old *scanArtistIndexRow
	if !newAsset {
		var savedHash string
		var valuesRaw, fileRaw, overrideRaw json.RawMessage
		var version int
		err := tx.QueryRow(ctx, `SELECT source_hash,"values",file_credits,override,version FROM artist_indexes WHERE asset_id=$1 FOR UPDATE`, assetID).Scan(&savedHash, &valuesRaw, &fileRaw, &overrideRaw, &version)
		if err == nil {
			old = &scanArtistIndexRow{SourceHash: savedHash, Version: version}
			for _, part := range []struct {
				raw    json.RawMessage
				target any
			}{{valuesRaw, &old.Values}, {fileRaw, &old.FileCredits}, {overrideRaw, &old.Override}} {
				if len(part.raw) > 0 {
					if !documentJSONUnicode(part.raw) {
						return errors.New("invalid stored artist JSON Unicode")
					}
					if err = tracksDecode(part.raw, part.target); err != nil {
						return err
					}
				}
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	next, changed, err := scanBuildArtistIndex(tags, raw, old, policies...)
	if err != nil || !changed {
		return err
	}
	values, err := json.Marshal(next.Values)
	if err != nil {
		return err
	}
	file, err := json.Marshal(next.FileCredits)
	if err != nil {
		return err
	}
	override, err := json.Marshal(next.Override)
	if err != nil {
		return err
	}
	if old == nil {
		_, err = tx.Exec(ctx, `INSERT INTO artist_indexes(asset_id,source_hash,"values",file_credits,override,version) VALUES($1,$2,$3::json,$4::json,$5::json,1)`, assetID, next.SourceHash, string(values), string(file), string(override))
	} else {
		var affected int64
		command, e := tx.Exec(ctx, `UPDATE artist_indexes SET source_hash=$2,"values"=$3::json,file_credits=$4::json,override=$5::json,version=$6 WHERE asset_id=$1 AND version=$7`, assetID, next.SourceHash, string(values), string(file), string(override), next.Version, old.Version)
		err = e
		affected = command.RowsAffected()
		if err == nil && affected != 1 {
			return &coreHTTPError{409, "아티스트 정보가 변경됐습니다. 다시 열어 주세요."}
		}
	}
	if err != nil {
		return err
	}
	if !newAsset {
		if _, err = tx.Exec(ctx, `DELETE FROM track_artists WHERE asset_id=$1`, assetID); err != nil {
			return err
		}
	}
	for _, item := range next.Values["artist_credits"].([]any) {
		c := item.(map[string]any)
		name := c["name"].(string)
		if _, err = tx.Exec(ctx, `INSERT INTO artists(id,name,name_key,musicbrainz_id) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, c["id"], name, normalized(name), c["musicbrainz_id"]); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO track_artists(asset_id,role,position,release_track_id,artist_id,credited_name,name_key,source) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, assetID, c["role"], c["position"], releaseTrackID, c["id"], name, normalized(name), c["source"]); err != nil {
			return err
		}
	}
	return nil
}
