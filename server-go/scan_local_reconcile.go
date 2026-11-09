package main

// Local derived identities and album families follow core/artists.py and
// core/album_groups.py. The caller owns the library lock and commit. Originals,
// recording IDs, listening history and source manual state are never replaced.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

func scanReconcileLocal(ctx context.Context, tx pgx.Tx, library string, doAlbums bool) (map[string]any, error) {
	result := map[string]any{}
	if doAlbums {
		groups, err := scanReconcileAlbums(ctx, tx, library)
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

type scanLocalArtistResolution struct {
	known, literal map[string]bool
	identified     map[string]string
}

// Compact joiners are ambiguous until every component is independently known.
// Use the same joiner set for context discovery so a combined name cannot
// establish itself as evidence. Structured names and explicit IDs stay literal.
var scanLocalArtistAmbiguous = regexp.MustCompile(`(?i)^(?:` + scanArtistWhitespace + `*&` + scanArtistWhitespace + `*|[,，;；]` + scanArtistWhitespace + `*|` + scanArtistWhitespace + `+with` + scanArtistWhitespace + `+)`)
var scanLocalArtistContextAmbiguous = regexp.MustCompile(`(?i)(?:&|[,，;；]|` + scanArtistWhitespace + `+with` + scanArtistWhitespace + `+)`)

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
		key := normalized(c.name)
		if c.source == "artists_tag" || c.source == "manual" || c.mbid != nil && *c.mbid != "" && c.source != "identified_name" {
			resolution.literal[key] = true
		}
		if c.source != "identified_name" && c.source != "split_tag" && c.mbid != nil && *c.mbid != "" {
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
				if ident == nil {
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
		if c.source == "identified_name" && resolution.identified[key] != ident || ident == "" && resolution.identified[key] != "" {
			candidates[c.asset] = true
		}
		if ident == "" && c.source != "artists_tag" && !resolution.literal[key] && len(scanLocalArtistParts(c.name, resolution.known)) > 1 {
			candidates[c.asset] = true
		}
	}
	ids := make([]string, 0, len(candidates))
	for id := range candidates {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	policies := map[string]artistNamePolicy{}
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
		if !modified {
			continue
		}
		if err = scanLocalStoreArtistIndex(ctx, tx, asset, track, old, next); err != nil {
			return changed, err
		}
		if err = scanRefreshCatalog(ctx, tx, asset, tags); err != nil {
			return changed, err
		}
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
		if ident := resolution.identified[key]; ident != "" && !manual[id] {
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

func scanReconcileAlbums(ctx context.Context, tx pgx.Tx, library string) (map[string]any, error) {
	report := map[string]any{"merged": 0, "duplicates": 0, "deferred": 0, "conflicts": 0, "ambiguous": 0}
	var rootName, identity string
	if err := tx.QueryRow(ctx, `SELECT root,root_identity FROM libraries WHERE id=$1`, library).Scan(&rootName, &identity); err != nil {
		return nil, err
	}
	if strings.HasPrefix(rootName, "navidrome:") || strings.HasPrefix(rootName, "subsonic:") {
		return report, nil
	}
	root, err := openLocalScanRoot(rootName, identity)
	if err != nil {
		return nil, err
	}
	defer root.close()
	rows, err := tx.Query(ctx, `SELECT a.id,a.release_track_id,t.release_id,a.relative_path,a.content_hash,a.size,a.mtime_ns,a.catalog_duplicate,jsonb_build_object('album',a.tags::jsonb->'album','album_artist',a.tags::jsonb->'album_artist','year',a.tags::jsonb->'year','musicbrainz_release_id',a.tags::jsonb->'musicbrainz_release_id','codec',a.tags::jsonb->'codec','disc_number',a.tags::jsonb->'disc_number','track_number',a.tags::jsonb->'track_number','title',a.tags::jsonb->'title') FROM file_assets a JOIN release_tracks t ON t.id=a.release_track_id LEFT JOIN remote_assets r ON r.asset_id=a.id WHERE a.library_id=$1 AND a.status='available' AND r.asset_id IS NULL ORDER BY a.relative_path,a.id`, library)
	if err != nil {
		return nil, err
	}
	families := map[string][]scanLocalAlbumItem{}
	memberships := map[string]map[string]bool{}
	order := []string{}
	for rows.Next() {
		var item scanLocalAlbumItem
		var tagsRaw json.RawMessage
		if err = rows.Scan(&item.id, &item.track, &item.release, &item.relative, &item.digest, &item.size, &item.mtime, &item.hidden, &tagsRaw); err != nil {
			rows.Close()
			return nil, err
		}
		info, e := scanReconcileStat(root, item.relative)
		if e != nil {
			report["deferred"] = report["deferred"].(int) + 1
			continue
		}
		size, mtime := scanLocalStat(info)
		if size != item.size || mtime != item.mtime {
			report["deferred"] = report["deferred"].(int) + 1
			continue
		}
		if err = tracksDecode(tagsRaw, &item.tags); err != nil {
			rows.Close()
			return nil, err
		}
		album, _ := item.tags["album"].(string)
		artists, e := scanLocalAlbumStrings(item.tags["album_artist"])
		if e != nil {
			rows.Close()
			return nil, e
		}
		mbids, e := scanLocalAlbumStrings(item.tags["musicbrainz_release_id"])
		if e != nil {
			rows.Close()
			return nil, e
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
			rows.Close()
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
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err = root.validate(); err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `SELECT source_id FROM release_redirects`)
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
		if len(rids) > 1 {
			for rid := range rids {
				ambiguous = ambiguous || len(memberships[rid]) > 1
			}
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
			if _, err = tx.Exec(ctx, `INSERT INTO release_redirects(source_id,target_id) SELECT $1::varchar,$2::varchar WHERE NOT EXISTS(SELECT 1 FROM file_assets a JOIN release_tracks t ON t.id=a.release_track_id WHERE t.release_id=$1 AND a.status='available') ON CONFLICT(source_id) DO UPDATE SET target_id=EXCLUDED.target_id`, source, target); err != nil {
				return nil, err
			}
		}
	}
	if err = root.validate(); err != nil {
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
		`INSERT INTO album_user_state(user_id,release_id,"values",version) SELECT DISTINCT ON(user_id) user_id,$2,"values",version+1 FROM album_user_state WHERE release_id=ANY($1::text[]) ORDER BY user_id,release_id ON CONFLICT(user_id,release_id) DO NOTHING`,
		`INSERT INTO artwork_states(user_id,release_id,hidden,version) SELECT DISTINCT ON(user_id) user_id,$2,hidden,version+1 FROM artwork_states WHERE release_id=ANY($1::text[]) ORDER BY user_id,release_id ON CONFLICT(user_id,release_id) DO NOTHING`,
		`INSERT INTO artwork_overrides(user_id,release_id,data,digest) SELECT DISTINCT ON(user_id) user_id,$2,data,digest FROM artwork_overrides WHERE release_id=ANY($1::text[]) ORDER BY user_id,release_id ON CONFLICT(user_id,release_id) DO NOTHING`,
	}
	for _, query := range queries {
		if _, err := tx.Exec(ctx, query, ids, target); err != nil {
			return fmt.Errorf("local album manual state copy: %w", err)
		}
	}
	return nil
}
