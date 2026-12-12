package main

// Local derived identities and album families follow core/artists.py and
// core/album_groups.py. The caller owns the library lock and commit. Originals,
// recording IDs, listening history and source manual state are never replaced.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/unicode/norm"
)

func scanReconcileLocal(ctx context.Context, tx pgx.Tx, library string, doAlbums bool, fs *scanLocalFS) (map[string]any, error) {
	result := map[string]any{}
	if doAlbums {
		groups, err := scanReconcileAlbumsWithFS(ctx, tx, library, fs)
		if err != nil {
			return nil, err
		}
		result["album_groups"] = groups
	}
	changed, err := scanReconcileArtists(ctx, tx)
	if err != nil {
		return nil, err
	}
	result["artist_identity_updates"] = changed
	return result, nil
}

// Refresh previously scanned files from stored tags. File bytes and timestamps
// are untouched, and the normal artist index builder preserves manual edits.
func scanBackfillArtistTags(ctx context.Context, tx pgx.Tx, library string, policy artistNamePolicy, includeRoleTags bool) (int, error) {
	type asset struct {
		ID        string
		Tags, Raw json.RawMessage
	}
	const batchSize = 250
	roleKeys := []string{}
	if includeRoleTags {
		roleKeys = scanExtraArtistTagKeys
	}
	processed := 0
	cursor := ""
	for {
		rows, err := tx.Query(ctx, `
SELECT a.id,a.tags,a.raw_tags FROM file_assets a
WHERE a.library_id=$1 AND a.id>$2
ORDER BY a.id LIMIT $3`, library, cursor, batchSize)
		if err != nil {
			return 0, err
		}
		batch, err := pgx.CollectRows(rows, pgx.RowToStructByPos[asset])
		if err != nil {
			return 0, err
		}
		for _, item := range batch {
			cursor = item.ID
			if !bytes.HasPrefix(bytes.TrimSpace(item.Raw), []byte("{")) {
				continue
			}
			var tags, raw map[string]any
			if err = tracksDecode(item.Tags, &tags); err != nil {
				return 0, err
			}
			if err = tracksDecode(item.Raw, &raw); err != nil {
				return 0, err
			}
			if !scanArtistBackfillNeeded(raw, roleKeys) {
				continue
			}
			if err = scanIndexArtists(ctx, tx, item.ID, library, tags, raw, policy); err != nil {
				return 0, err
			}
			if err = scanRefreshCatalog(ctx, tx, item.ID, tags); err != nil {
				return 0, err
			}
			processed++
		}
		if len(batch) < batchSize {
			return processed, nil
		}
	}
}

// Decode legacy JSON in Go because PostgreSQL JSON functions reject stored
// escape sequences such as U+0000 even when they are in unrelated tags.
func scanArtistBackfillNeeded(raw map[string]any, roleKeys []string) bool {
	for name, value := range raw {
		if slices.Contains(roleKeys, strings.ToLower(name)) {
			return true
		}
		if !slices.Contains(scanArtistSlotTagKeys, strings.ToLower(norm.NFKC.String(name))) {
			continue
		}
		values, ok := value.([]any)
		if !ok {
			values = []any{value}
		}
		for _, slot := range values {
			text, ok := slot.(string)
			if !ok || strings.Trim(text, scanArtistSlotWhitespace) == "" {
				return true
			}
		}
	}
	return false
}

// Old scans already stored the Xiph comments. Project only matching assets and
// preserve the raw tags, file identity and the rest of the catalog metadata.
func scanBackfillR128Tags(ctx context.Context, tx pgx.Tx, library string) (int64, error) {
	type asset struct {
		ID  string
		Raw json.RawMessage
	}
	type projection struct {
		ID    string           `json:"id"`
		Gains map[string]int64 `json:"gains"`
	}
	const batchSize = 250
	var updated int64
	cursor := ""
	for {
		rows, err := tx.Query(ctx, `
SELECT id,raw_tags FROM file_assets
WHERE library_id=$1 AND id>$2
ORDER BY id LIMIT $3`, library, cursor, batchSize)
		if err != nil {
			return 0, err
		}
		batch, err := pgx.CollectRows(rows, pgx.RowToStructByPos[asset])
		if err != nil {
			return 0, err
		}
		projections := make([]projection, 0, len(batch))
		for _, item := range batch {
			cursor = item.ID
			if !bytes.HasPrefix(bytes.TrimSpace(item.Raw), []byte("{")) {
				continue
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(item.Raw, &raw); err != nil {
				return 0, err
			}
			gains := map[string]int64{}
			for _, key := range scanLocalR128Keys {
				var values []string
				var matches int
				for name, value := range raw {
					if strings.EqualFold(name, key) {
						matches++
						if json.Unmarshal(value, &values) != nil {
							values = nil
						}
					}
				}
				if gain, valid := scanLocalR128Gain(values); matches == 1 && valid {
					gains[key] = gain
				}
			}
			if len(gains) != 0 {
				projections = append(projections, projection{ID: item.ID, Gains: gains})
			}
		}
		if len(projections) != 0 {
			result, err := tx.Exec(ctx, `
UPDATE file_assets a SET tags=a.tags||p.gains
FROM jsonb_to_recordset($1::jsonb) AS p(id varchar,gains jsonb)
WHERE a.id=p.id AND NOT a.tags @> p.gains`, projections)
			if err != nil {
				return 0, err
			}
			updated += result.RowsAffected()
		}
		if len(batch) < batchSize {
			return updated, nil
		}
	}
}

type scanLocalArtistResolution struct {
	known, literal map[string]bool
	identified     map[string]string
}

// Compact joiners are ambiguous until every component is independently known.
// Use the same joiner set for context discovery so a combined name cannot
// establish itself as evidence. Structured names and explicit IDs stay literal.
var scanLocalArtistAmbiguous = regexp.MustCompile(`(?i)^(?:` + scanArtistWhitespace + `*[&＆]` + scanArtistWhitespace + `*|[,，;；]` + scanArtistWhitespace + `*|` + scanArtistWhitespace + `+with` + scanArtistWhitespace + `+)`)
var scanLocalArtistContextAmbiguous = regexp.MustCompile(`(?i)(?:[&＆,，;；]|` + scanArtistWhitespace + `+with` + scanArtistWhitespace + `+)`)

func scanLocalArtistParts(name string, known map[string]bool) []string {
	if explicit := scanArtistSplit(name); len(explicit) > 1 {
		return explicit
	}
	brackets := map[rune]rune{'(': ')', '[': ']', '｛': '｝', '（': '）', '［': '］', '{': '}', '「': '」', '『': '』', '【': '】', '〈': '〉', '《': '》'}
	closing := map[rune]bool{}
	for _, end := range brackets {
		closing[end] = true
	}
	stack, cuts := []rune{}, [][2]int{}
	for offset, char := range name {
		if len(cuts) > 0 && offset < cuts[len(cuts)-1][1] {
			continue
		}
		if end, exists := brackets[char]; exists {
			stack = append(stack, end)
		} else if closing[char] {
			if len(stack) == 0 || stack[len(stack)-1] != char {
				return []string{name}
			}
			stack = stack[:len(stack)-1]
		} else if len(stack) == 0 {
			if match := scanLocalArtistAmbiguous.FindStringIndex(name[offset:]); match != nil {
				cuts = append(cuts, [2]int{offset, offset + match[1]})
			}
		}
	}
	if len(stack) > 0 || len(cuts) == 0 {
		return []string{name}
	}
	parts, start := []string{}, 0
	for _, cut := range cuts {
		parts = append(parts, documentStrip(name[start:cut[0]]))
		start = cut[1]
	}
	parts = append(parts, documentStrip(name[start:]))
	for _, part := range parts {
		if part == "" || !known[normalized(part)] {
			return []string{name}
		}
	}
	return parts
}

type scanLocalArtistStoredCredit struct {
	asset, name, source, artist string
	mbid                        *string
}

func scanLocalArtistDerived(source string) bool {
	return source == "split_tag" || source == "identified_name"
}

func scanLocalResolutionContext(ctx context.Context, tx pgx.Tx, excludeAsset string) (scanLocalArtistResolution, []scanLocalArtistStoredCredit, error) {
	resolution := scanLocalArtistResolution{known: map[string]bool{}, literal: map[string]bool{}, identified: map[string]string{}}
	rows, err := tx.Query(ctx, `SELECT t.asset_id,t.credited_name,t.source,t.artist_id,a.musicbrainz_id FROM track_artists t JOIN artists a ON a.id=t.artist_id WHERE ($1='' OR t.asset_id<>$1) ORDER BY t.asset_id,t.role,t.position`, excludeAsset)
	if err != nil {
		return resolution, nil, err
	}
	defer rows.Close()
	credits := []scanLocalArtistStoredCredit{}
	identified := map[string]map[string]bool{}
	for rows.Next() {
		var c scanLocalArtistStoredCredit
		if err = rows.Scan(&c.asset, &c.name, &c.source, &c.artist, &c.mbid); err != nil {
			return resolution, nil, err
		}
		credits = append(credits, c)
		// Inference cannot supply the independent evidence that keeps it valid.
		if scanLocalArtistDerived(c.source) {
			continue
		}
		key := normalized(c.name)
		if c.source == "artists_tag" || c.source == "manual" || c.mbid != nil && *c.mbid != "" {
			resolution.literal[key] = true
		}
		if c.mbid != nil && *c.mbid != "" {
			if identified[key] == nil {
				identified[key] = map[string]bool{}
			}
			identified[key][*c.mbid] = true
		}
		if !scanLocalArtistContextAmbiguous.MatchString(c.name) || resolution.literal[key] {
			resolution.known[key] = true
		}
	}
	if err = rows.Err(); err != nil {
		return resolution, nil, err
	}
	for key, ids := range identified {
		if len(ids) == 1 {
			for id := range ids {
				resolution.identified[key] = id
			}
		}
	}
	return resolution, credits, nil
}

func scanLocalArtistProject(credits []any, tags map[string]any, issues any) map[string]any {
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
		values[field], values[field+"_ids"] = names, ids
	}
	return values
}

func scanLocalResolveArtistIndex(tags, raw map[string]any, old *scanArtistIndexRow, resolution scanLocalArtistResolution, policies ...artistNamePolicy) (*scanArtistIndexRow, bool, error) {
	var policy artistNamePolicy
	if len(policies) > 0 {
		policy = policies[0]
	}
	forced := *old
	forced.SourceHash = ""
	next, _, err := scanBuildArtistIndex(tags, raw, &forced, policy)
	if err != nil {
		return nil, false, err
	}
	if old.Override == nil {
		// Online evidence protects credited names and explicit IDs. Other roles
		// may still inherit an unambiguous identity, as with plain file credits.
		hasEvidence := next.FileCredits["evidence"] != nil
		credits, ok := next.Values["artist_credits"].([]any)
		if !ok {
			return nil, false, errors.New("invalid artist credit projection")
		}
		resolved, positions := []any{}, map[string]int{}
		issues, _ := next.Values["artist_credit_issues"].([]any)
		for _, item := range credits {
			c := item.(map[string]any)
			name := c["name"].(string)
			role := c["role"].(string)
			parts := []string{name}
			if !hasEvidence && c["musicbrainz_id"] == nil && c["source"] != "artists_tag" && !resolution.literal[normalized(name)] && !policy.literal(name) {
				parts = scanLocalArtistParts(name, resolution.known)
			}
			for _, part := range parts {
				v := scanArtistCopy(c).(map[string]any)
				ident := c["musicbrainz_id"]
				if ident == nil && !scanArtistHasIDMismatch(issues, role) {
					if id := resolution.identified[normalized(part)]; id != "" {
						ident = id
					}
				}
				source := c["source"]
				if len(parts) > 1 {
					source = "split_tag"
				}
				if ident != nil && c["musicbrainz_id"] == nil {
					source = "identified_name"
				}
				v["name"], v["musicbrainz_id"], v["source"], v["position"] = part, ident, source, positions[role]
				positions[role]++
				v["id"] = scanArtistIdentity(part, ident)
				resolved = append(resolved, v)
			}
		}
		evidence, hasProjection := next.Values["artist_evidence"]
		next.Values = scanLocalArtistProject(resolved, tags, next.Values["artist_credit_issues"])
		if hasProjection {
			next.Values["artist_evidence"] = evidence
		}
	}
	before, err := scanArtistHash([]any{old.Values, old.FileCredits})
	if err != nil {
		return nil, false, err
	}
	after, err := scanArtistHash([]any{next.Values, next.FileCredits})
	if err != nil {
		return nil, false, err
	}
	if before == after {
		return old, false, nil
	}
	return next, true, nil
}

func scanReconcileArtists(ctx context.Context, tx pgx.Tx) (int, error) {
	resolution, credits, err := scanLocalResolutionContext(ctx, tx, "")
	if err != nil {
		return 0, err
	}
	candidates, manual := map[string]bool{}, map[string]bool{}
	for _, c := range credits {
		key := normalized(c.name)
		ident := ""
		if c.mbid != nil {
			ident = *c.mbid
		}
		if c.source == "manual" {
			manual[c.artist] = true
		}
		// The compound spelling only survives in the file credits after a split.
		// A component with an inferred MBID is stored as identified_name.
		if scanLocalArtistDerived(c.source) || ident == "" && resolution.identified[key] != "" {
			candidates[c.asset] = true
		} else if ident == "" && c.source != "artists_tag" && !resolution.literal[key] && len(scanLocalArtistParts(c.name, resolution.known)) > 1 {
			candidates[c.asset] = true
		}
	}
	ids := make([]string, 0, len(candidates))
	for id := range candidates {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	policies := map[string]artistNamePolicy{}
	unresolved := map[string]bool{}
	changedLibraries := map[string]bool{}
	changed := 0
	for _, asset := range ids {
		var library, track string
		var tagsRaw, rawRaw, valuesRaw, fileRaw, overrideRaw json.RawMessage
		old := &scanArtistIndexRow{}
		err = tx.QueryRow(ctx, `SELECT a.library_id,a.release_track_id,a.tags,a.raw_tags,i.source_hash,i."values",i.file_credits,i.override,i.version FROM file_assets a JOIN artist_indexes i ON i.asset_id=a.id WHERE a.id=$1 FOR UPDATE OF i`, asset).Scan(&library, &track, &tagsRaw, &rawRaw, &old.SourceHash, &valuesRaw, &fileRaw, &overrideRaw, &old.Version)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return changed, err
		}
		tags, raw := map[string]any{}, map[string]any{}
		for _, part := range []struct {
			raw    []byte
			target any
		}{{tagsRaw, &tags}, {rawRaw, &raw}, {valuesRaw, &old.Values}, {fileRaw, &old.FileCredits}, {overrideRaw, &old.Override}} {
			if len(part.raw) > 0 {
				if err = tracksDecode(part.raw, part.target); err != nil {
					return changed, err
				}
			}
		}
		if old.Override != nil {
			continue
		}
		policy, loaded := policies[library]
		if !loaded {
			policy, err = readArtistNamePolicy(ctx, tx, library)
			if err != nil {
				return changed, err
			}
			policies[library] = policy
		}
		next, modified, e := scanLocalResolveArtistIndex(tags, raw, old, resolution, policy)
		if e != nil {
			return changed, e
		}
		issues, _ := next.Values["artist_credit_issues"].([]any)
		if len(issues) > 0 {
			credits, _ := next.Values["artist_credits"].([]any)
			for _, item := range credits {
				credit := item.(map[string]any)
				if credit["musicbrainz_id"] == nil && scanArtistHasIDMismatch(issues, credit["role"].(string)) {
					unresolved[credit["id"].(string)] = true
				}
			}
		}
		if !modified {
			continue
		}
		if err = scanLocalStoreArtistIndex(ctx, tx, asset, track, old, next); err != nil {
			return changed, err
		}
		if err = scanRefreshCatalog(ctx, tx, asset, tags); err != nil {
			return changed, err
		}
		changedLibraries[library] = true
		changed++
	}
	// Redirect only unambiguous names; every manually credited identity remains.
	rows, err := tx.Query(ctx, `SELECT id,name,name_key FROM artists WHERE musicbrainz_id IS NULL`)
	if err != nil {
		return changed, err
	}
	redirects := map[string]string{}
	for rows.Next() {
		var id, name, key string
		if err = rows.Scan(&id, &name, &key); err != nil {
			rows.Close()
			return changed, err
		}
		if ident := resolution.identified[key]; ident != "" && !manual[id] && !unresolved[id] {
			redirects[id] = scanArtistIdentity(name, ident)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return changed, err
	}
	rows, err = tx.Query(ctx, `SELECT source_id,target_id FROM artist_redirects`)
	if err != nil {
		return changed, err
	}
	existing := map[string]string{}
	for rows.Next() {
		var source, target string
		if err = rows.Scan(&source, &target); err != nil {
			rows.Close()
			return changed, err
		}
		existing[source] = target
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return changed, err
	}
	for source := range existing {
		if _, exists := redirects[source]; !exists {
			if _, err = tx.Exec(ctx, `DELETE FROM artist_redirects WHERE source_id=$1`, source); err != nil {
				return changed, err
			}
		}
	}
	for source, target := range redirects {
		if existing[source] == target {
			continue
		}
		if _, err = tx.Exec(ctx, `INSERT INTO artist_redirects(source_id,target_id) SELECT $1,id FROM artists WHERE id=$2 ON CONFLICT(source_id) DO UPDATE SET target_id=EXCLUDED.target_id`, source, target); err != nil {
			return changed, err
		}
	}
	if changed > 0 {
		libraries := make([]string, 0, len(changedLibraries))
		for library := range changedLibraries {
			libraries = append(libraries, library)
		}
		if _, err = tx.Exec(ctx, `UPDATE libraries SET catalog_revision=catalog_revision+1 WHERE id=ANY($1::varchar[])`, libraries); err != nil {
			return changed, err
		}
		if _, err = tx.Exec(ctx, `UPDATE playback_sessions SET version=version+1,queue_version=queue_version+1`); err != nil {
			return changed, err
		}
	}
	return changed, nil
}

func scanLocalStoreArtistIndex(ctx context.Context, tx pgx.Tx, asset, track string, old, next *scanArtistIndexRow) error {
	values, err := json.Marshal(next.Values)
	if err != nil {
		return err
	}
	file, err := json.Marshal(next.FileCredits)
	if err != nil {
		return err
	}
	command, err := tx.Exec(ctx, `UPDATE artist_indexes SET source_hash=$2,"values"=$3::json,file_credits=$4::json,version=$5 WHERE asset_id=$1 AND version=$6`, asset, next.SourceHash, string(values), string(file), next.Version, old.Version)
	if err != nil {
		return err
	}
	if command.RowsAffected() != 1 {
		return &coreHTTPError{409, "아티스트 정보가 변경됐습니다. 다시 열어 주세요."}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM track_artists WHERE asset_id=$1`, asset); err != nil {
		return err
	}
	for _, item := range next.Values["artist_credits"].([]any) {
		c := item.(map[string]any)
		name := c["name"].(string)
		if _, err = tx.Exec(ctx, `INSERT INTO artists(id,name,name_key,musicbrainz_id) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, c["id"], name, normalized(name), c["musicbrainz_id"]); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO track_artists(asset_id,role,position,release_track_id,artist_id,credited_name,name_key,source) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, asset, c["role"], c["position"], track, c["id"], name, normalized(name), c["source"]); err != nil {
			return err
		}
	}
	return nil
}

var scanLocalDiscFolder = regexp.MustCompile(`(?i)^(?:cd|dis[ck]|disk)[` + strings.TrimSuffix(strings.TrimPrefix(scanArtistWhitespace, "["), "]") + `._-]*0*([1-9][0-9]*)$`)

func scanLocalAlbumFolder(relative, album string, disc any) string {
	parent := path.Dir(relative)
	if match := scanLocalDiscFolder.FindStringSubmatch(path.Base(parent)); match != nil && tracksTruth(disc) && path.Dir(parent) != "." {
		left, lerr := tracksInteger(match[1], false)
		right, rerr := tracksInteger(disc, false)
		if lerr == nil && rerr == nil && left.Cmp(right) == 0 {
			parent = path.Dir(parent)
		}
	}
	for path.Dir(parent) != "." && path.Dir(parent) != "/" && normalized(path.Base(parent)) == normalized(path.Base(path.Dir(parent))) {
		parent = path.Dir(parent)
	}
	for folder := parent; folder != "." && folder != "/"; folder = path.Dir(folder) {
		if normalized(path.Base(folder)) == normalized(album) {
			parent = folder
			for path.Dir(parent) != "." && normalized(path.Base(parent)) == normalized(path.Base(path.Dir(parent))) {
				parent = path.Dir(parent)
			}
			break
		}
	}
	return parent
}

type scanLocalAlbumItem struct {
	id, track, release, relative, digest, size, mtime string
	hidden                                            bool
	tags                                              map[string]any
}

const (
	scanLocalEditionGroupPrefix = "mbr1:"
	albumManualEditionPrefix    = "manual-edition-v1:"
)

func scanLocalAlbumStrings(value any) ([]string, error) {
	if value == nil {
		return []string{}, nil
	}
	out := []string{}
	switch v := value.(type) {
	case []string:
		return append(out, v...), nil
	case []any:
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, errors.New("invalid album grouping array")
			}
			out = append(out, s)
		}
	default:
		return nil, errors.New("invalid album grouping array")
	}
	return out, nil
}

func scanLocalMusicBrainzReleaseID(value any) string {
	values, err := scanLocalAlbumStrings(value)
	if err != nil {
		return ""
	}
	var edition string
	for _, raw := range values {
		id := strings.ToLower(raw)
		if !validUUID(id) || len(strings.ReplaceAll(id, "-", "")) != 32 ||
			id == "00000000-0000-0000-0000-000000000000" || (edition != "" && edition != id) {
			return ""
		}
		edition = id
	}
	return edition
}

func scanLocalProtectExistingAlbum(ctx context.Context, tx pgx.Tx, release string) (bool, error) {
	var protected bool
	err := tx.QueryRow(ctx, `SELECT
 starts_with(g.grouping_key,$2)
 OR EXISTS(SELECT 1 FROM album_user_state WHERE release_id=g.id)
 OR EXISTS(SELECT 1 FROM artwork_states WHERE release_id=g.id)
 OR EXISTS(SELECT 1 FROM artwork_overrides WHERE release_id=g.id)
 OR EXISTS(SELECT 1 FROM release_redirects WHERE source_id=g.id OR target_id=g.id)
FROM releases g WHERE g.id=$1 FOR UPDATE OF g`, release, albumManualEditionPrefix).Scan(&protected)
	if err != nil || protected {
		return protected, err
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT f.tags->'musicbrainz_release_id'
FROM release_tracks t JOIN file_assets f ON f.release_track_id=t.id WHERE t.release_id=$1`, release)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var edition string
	for rows.Next() {
		var raw json.RawMessage
		var tags any
		if err = rows.Scan(&raw); err != nil {
			return false, err
		}
		if len(raw) > 0 {
			if err = tracksDecode(raw, &tags); err != nil {
				return false, err
			}
		}
		id := scanLocalMusicBrainzReleaseID(tags)
		if id != "" {
			if edition != "" && edition != id {
				return true, nil
			}
			edition = id
		}
	}
	return false, rows.Err()
}

func scanReconcileAlbums(ctx context.Context, tx pgx.Tx, library string) (map[string]any, error) {
	return scanReconcileAlbumsWithFS(ctx, tx, library, nil)
}

func scanReconcileAlbumsWithFS(ctx context.Context, tx pgx.Tx, library string, fs *scanLocalFS) (map[string]any, error) {
	report := map[string]any{"merged": 0, "duplicates": 0, "deferred": 0, "conflicts": 0, "ambiguous": 0}
	var rootName, identity string
	if err := tx.QueryRow(ctx, `SELECT root,root_identity FROM libraries WHERE id=$1`, library).Scan(&rootName, &identity); err != nil {
		return nil, err
	}
	if strings.HasPrefix(rootName, "navidrome:") || strings.HasPrefix(rootName, "subsonic:") {
		return report, nil
	}
	var root *scanLocalRoot
	check := func(operation func() error) error {
		if fs == nil {
			return operation()
		}
		return fs.call(ctx, func(*scanLocalRoot) error { return operation() })
	}
	err := check(func() error {
		var err error
		root, err = openLocalScanRoot(rootName, identity)
		if fs != nil && root != nil {
			fs.extraRoots = append(fs.extraRoots, root)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if fs == nil {
		defer root.close()
	}
	// Release each bounded result before checking files. Storage latency must
	// not hold a PostgreSQL statement open while the server is sending rows.
	if _, err = tx.Exec(ctx, `DECLARE scan_local_album_rows NO SCROLL CURSOR FOR
SELECT a.id,a.release_track_id,t.release_id,a.relative_path,a.content_hash,a.size,a.mtime_ns,a.catalog_duplicate,a.status,g.grouping_key,
       jsonb_build_object('album',a.tags::jsonb->'album','album_artist',a.tags::jsonb->'album_artist',
                          'year',a.tags::jsonb->'year','musicbrainz_release_id',a.tags::jsonb->'musicbrainz_release_id',
                          'codec',a.tags::jsonb->'codec','disc_number',a.tags::jsonb->'disc_number',
                          'track_number',a.tags::jsonb->'track_number','title',a.tags::jsonb->'title')
FROM file_assets a
JOIN release_tracks t ON t.id=a.release_track_id
JOIN releases g ON g.id=t.release_id
LEFT JOIN remote_assets r ON r.asset_id=a.id
WHERE a.library_id=$1 AND r.asset_id IS NULL
ORDER BY a.relative_path,a.id`, pgx.QueryExecModeExec, library); err != nil {
		return nil, err
	}
	type albumInput struct {
		item        scanLocalAlbumItem
		tags        json.RawMessage
		status      string
		groupingKey string
	}
	const pageSize = 256
	fetch := fmt.Sprintf("FETCH FORWARD %d FROM scan_local_album_rows", pageSize)
	page := make([]albumInput, 0, pageSize)
	families := map[string][]scanLocalAlbumItem{}
	memberships := map[string]map[string]bool{}
	knownEdition := map[string]string{}
	mixedEdition := map[string]bool{}
	editionGroup := map[string]bool{}
	manualEdition := map[string]bool{}
	order := []string{}
	for {
		rows, err := tx.Query(ctx, fetch)
		if err != nil {
			return nil, err
		}
		page, err = pgx.AppendRows(page[:0], rows, func(row pgx.CollectableRow) (albumInput, error) {
			var input albumInput
			item := &input.item
			err := row.Scan(&item.id, &item.track, &item.release, &item.relative, &item.digest,
				&item.size, &item.mtime, &item.hidden, &input.status, &input.groupingKey, &input.tags)
			return input, err
		})
		if err != nil {
			return nil, err
		}
		for _, input := range page {
			if err = ctx.Err(); err != nil {
				return nil, err
			}
			item := input.item
			editionGroup[item.release] = strings.HasPrefix(input.groupingKey, scanLocalEditionGroupPrefix)
			manualEdition[item.release] = strings.HasPrefix(input.groupingKey, albumManualEditionPrefix)
			if err = tracksDecode(input.tags, &item.tags); err != nil {
				return nil, err
			}
			edition := scanLocalMusicBrainzReleaseID(item.tags["musicbrainz_release_id"])
			// A retag can no longer implicitly transfer a track out of the
			// MusicBrainz edition in which it was initially registered.
			if editionGroup[item.release] && (edition == "" ||
				!strings.HasPrefix(input.groupingKey, scanLocalEditionGroupPrefix+strings.ReplaceAll(edition, "-", "")+":")) {
				mixedEdition[item.release] = true
			}
			if edition != "" {
				mixedEdition[item.release] = mixedEdition[item.release] ||
					(knownEdition[item.release] != "" && knownEdition[item.release] != edition)
				knownEdition[item.release] = edition
			}
			// Missing files can still establish that a legacy album contains
			// multiple editions. They cannot participate in a merge.
			if input.status != "available" {
				continue
			}
			var info os.FileInfo
			e := check(func() error {
				var err error
				info, err = scanReconcileStat(root, item.relative)
				return err
			})
			if errors.Is(e, context.DeadlineExceeded) || errors.Is(e, context.Canceled) {
				return nil, e
			}
			if e != nil {
				report["deferred"] = report["deferred"].(int) + 1
				continue
			}
			size, mtime := scanLocalStat(info)
			if size != item.size || mtime != item.mtime {
				report["deferred"] = report["deferred"].(int) + 1
				continue
			}
			album, _ := item.tags["album"].(string)
			artists, e := scanLocalAlbumStrings(item.tags["album_artist"])
			if e != nil {
				return nil, e
			}
			mbids, e := scanLocalAlbumStrings(item.tags["musicbrainz_release_id"])
			if e != nil {
				return nil, e
			}
			if edition != "" {
				mbids = []string{edition}
			}
			for i := range artists {
				artists[i] = normalized(artists[i])
			}
			sort.Strings(artists)
			sort.Strings(mbids)
			// The canonical encoder accepts JSON arrays ([]any), not Go []string.
			// Keep order and empty values intact when constructing the family key.
			artistValues, mbidValues := make([]any, len(artists)), make([]any, len(mbids))
			for i, value := range artists {
				artistValues[i] = value
			}
			for i, value := range mbids {
				mbidValues[i] = value
			}
			key, e := pythonCompactJSON([]any{scanLocalAlbumFolder(item.relative, album, item.tags["disc_number"]), normalized(album), artistValues, item.tags["year"], mbidValues, item.tags["codec"]})
			if e != nil {
				return nil, e
			}
			if _, exists := families[key]; !exists {
				order = append(order, key)
			}
			families[key] = append(families[key], item)
			if memberships[item.release] == nil {
				memberships[item.release] = map[string]bool{}
			}
			memberships[item.release][key] = true
		}
		if len(page) < pageSize {
			break
		}
	}
	if _, err = tx.Exec(ctx, `CLOSE scan_local_album_rows`); err != nil {
		return nil, err
	}
	if err = check(root.validate); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT source_id FROM release_redirects`)
	if err != nil {
		return nil, err
	}
	redirected := map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		redirected[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	touched := false
	for _, key := range order {
		items := families[key]
		rids := map[string]bool{}
		for _, item := range items {
			rids[item.release] = true
		}
		ambiguous := false
		legacyCount := 0
		if len(rids) > 1 {
			for rid := range rids {
				ambiguous = ambiguous || manualEdition[rid] || mixedEdition[rid] || len(memberships[rid]) > 1
				if !editionGroup[rid] {
					legacyCount++
				}
			}
			// A new edition release may join one unambiguous legacy album,
			// but it cannot cause two legacy album identities to coalesce.
			ambiguous = ambiguous || (legacyCount > 1 && legacyCount < len(rids))
		}
		if ambiguous {
			report["ambiguous"] = report["ambiguous"].(int) + 1
			continue
		}
		ids := make([]string, 0, len(rids))
		for rid := range rids {
			ids = append(ids, rid)
		}
		if len(ids) > 1 {
			conflict, e := scanLocalAlbumConflict(ctx, tx, ids)
			if e != nil {
				return nil, e
			}
			if conflict {
				report["conflicts"] = report["conflicts"].(int) + 1
				continue
			}
		}
		best := func(rid string) scanLocalAlbumItem {
			var chosen scanLocalAlbumItem
			for _, item := range items {
				if item.release == rid && (chosen.id == "" || scanLocalAlbumPathLess(item, chosen)) {
					chosen = item
				}
			}
			return chosen
		}
		sort.Slice(ids, func(i, j int) bool {
			if legacyCount == 1 && editionGroup[ids[i]] != editionGroup[ids[j]] {
				return !editionGroup[ids[i]]
			}
			if redirected[ids[i]] != redirected[ids[j]] {
				return !redirected[ids[i]]
			}
			a, b := best(ids[i]), best(ids[j])
			if a.relative != b.relative {
				return scanLocalAlbumPathLess(a, b)
			}
			return ids[i] < ids[j]
		})
		target := ids[0]
		if redirected[target] {
			if _, err = tx.Exec(ctx, `DELETE FROM release_redirects WHERE source_id=$1`, target); err != nil {
				return nil, err
			}
			delete(redirected, target)
		}
		moved := []string{}
		for _, item := range items {
			if item.release != target {
				moved = append(moved, item.track)
			}
		}
		if len(moved) > 0 {
			if _, err = tx.Exec(ctx, `UPDATE release_tracks SET release_id=$2 WHERE id=ANY($1::text[])`, moved, target); err != nil {
				return nil, err
			}
			report["merged"] = report["merged"].(int) + len(ids) - 1
			touched = true
			if err = scanLocalCopyAlbumState(ctx, tx, ids, target); err != nil {
				return nil, err
			}
		}
		replicas := map[string][]scanLocalAlbumItem{}
		for _, item := range items {
			title, _ := item.tags["title"].(string)
			replica, e := pythonCompactJSON([]any{item.digest, item.tags["disc_number"], item.tags["track_number"], normalized(title)})
			if e != nil {
				return nil, e
			}
			replicas[replica] = append(replicas[replica], item)
		}
		for _, copies := range replicas {
			sort.Slice(copies, func(i, j int) bool { return scanLocalAlbumPathLess(copies[i], copies[j]) })
			parent := path.Dir(copies[0].relative)
			for _, item := range copies {
				flag := path.Dir(item.relative) != parent
				if flag {
					report["duplicates"] = report["duplicates"].(int) + 1
				}
				if flag != item.hidden {
					if _, err = tx.Exec(ctx, `UPDATE file_assets SET catalog_duplicate=$2 WHERE id=$1`, item.id, flag); err != nil {
						return nil, err
					}
					touched = true
				}
			}
		}
		for _, source := range ids[1:] {
			if _, err = tx.Exec(ctx, `WITH redirect AS (SELECT $1::varchar AS source_id,$2::varchar AS target_id)
 INSERT INTO release_redirects(source_id,target_id)
 SELECT source_id,target_id FROM redirect WHERE NOT EXISTS(
   SELECT 1 FROM file_assets a JOIN release_tracks t ON t.id=a.release_track_id
   WHERE t.release_id=redirect.source_id AND a.status='available'
 ) ON CONFLICT(source_id) DO UPDATE SET target_id=EXCLUDED.target_id`, source, target); err != nil {
				return nil, err
			}
		}
	}
	if err = check(root.validate); err != nil {
		return nil, err
	}
	if touched {
		if _, err = tx.Exec(ctx, `UPDATE libraries SET catalog_revision=catalog_revision+1 WHERE id=$1`, library); err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `UPDATE playback_sessions SET version=version+1,queue_version=queue_version+1`); err != nil {
			return nil, err
		}
	}
	return report, nil
}

func scanLocalAlbumPathLess(a, b scanLocalAlbumItem) bool {
	da, db := strings.Count(a.relative, "/"), strings.Count(b.relative, "/")
	if da != db {
		return da < db
	}
	if a.relative != b.relative {
		return a.relative < b.relative
	}
	return a.id < b.id
}

func scanLocalAlbumConflict(ctx context.Context, tx pgx.Tx, ids []string) (bool, error) {
	// Release FK checks serialize newly inserted manual state while signatures
	// and copies are evaluated. Writers must also fence redirect resolution.
	locked, err := tx.Query(ctx, `SELECT id FROM releases WHERE id=ANY($1::text[]) ORDER BY id FOR UPDATE`, ids)
	if err != nil {
		return false, err
	}
	for locked.Next() {
		var id string
		if err = locked.Scan(&id); err != nil {
			locked.Close()
			return false, err
		}
	}
	err = locked.Err()
	locked.Close()
	if err != nil {
		return false, err
	}
	// Lock state rows before comparing signatures. Artwork data stays in SQL.
	for _, table := range []string{"album_user_state", "artwork_states", "artwork_overrides"} {
		rows, err := tx.Query(ctx, `SELECT user_id,release_id FROM `+table+` WHERE release_id=ANY($1::text[]) FOR UPDATE`, ids)
		if err != nil {
			return false, err
		}
		for rows.Next() {
			var user, rid string
			if err = rows.Scan(&user, &rid); err != nil {
				rows.Close()
				return false, err
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, err
		}
	}
	var conflict bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT user_id FROM album_user_state WHERE release_id=ANY($1::text[]) GROUP BY user_id HAVING count(DISTINCT "values"::jsonb)>1) OR EXISTS(SELECT user_id FROM artwork_states WHERE release_id=ANY($1::text[]) GROUP BY user_id HAVING count(DISTINCT hidden)>1) OR EXISTS(SELECT user_id FROM artwork_overrides WHERE release_id=ANY($1::text[]) GROUP BY user_id HAVING count(DISTINCT digest)>1)`, ids).Scan(&conflict)
	return conflict, err
}

func scanLocalCopyAlbumState(ctx context.Context, tx pgx.Tx, ids []string, target string) error {
	queries := []string{
		`INSERT INTO album_user_state(user_id,release_id,"values",version) SELECT DISTINCT ON(user_id) user_id,$2::varchar,"values",version+1 FROM album_user_state WHERE release_id=ANY($1::text[]) ORDER BY user_id,release_id ON CONFLICT(user_id,release_id) DO NOTHING`,
		`INSERT INTO artwork_states(user_id,release_id,hidden,version) SELECT DISTINCT ON(user_id) user_id,$2::varchar,hidden,version+1 FROM artwork_states WHERE release_id=ANY($1::text[]) ORDER BY user_id,release_id ON CONFLICT(user_id,release_id) DO NOTHING`,
		`INSERT INTO artwork_overrides(user_id,release_id,data,digest) SELECT DISTINCT ON(user_id) user_id,$2::varchar,data,digest FROM artwork_overrides WHERE release_id=ANY($1::text[]) ORDER BY user_id,release_id ON CONFLICT(user_id,release_id) DO NOTHING`,
	}
	for _, query := range queries {
		if _, err := tx.Exec(ctx, query, ids, target); err != nil {
			return fmt.Errorf("local album manual state copy: %w", err)
		}
	}
	return nil
}
