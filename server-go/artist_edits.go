package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type artistEditInput struct {
	Expected        int
	Credits         any
	Names           []string
	Revision        string
	PreviewRevision string
}

func artistEditInvalid() error {
	return &coreHTTPError{422, "아티스트 정보 형식이 올바르지 않습니다."}
}
func artistEditConflict() error {
	return &coreHTTPError{409, "아티스트 정보가 변경됐습니다. 다시 열어 주세요."}
}

func parseArtistEdit(raw []byte, mode string) (artistEditInput, error) {
	var in artistEditInput
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return in, artistEditInvalid()
	}
	if mode == "split" {
		expectedFields := 2
		if value, exists := fields["preview_revision"]; exists {
			previewRevision, ok := value.(string)
			if !ok || !desktopValidSHA(previewRevision) {
				return in, artistEditInvalid()
			}
			in.PreviewRevision = previewRevision
			expectedFields++
		}
		if len(fields) != expectedFields {
			return in, artistEditInvalid()
		}
		rev, ok := fields["expected_revision"].(string)
		if !ok || utf8.RuneCountInString(rev) != 64 {
			return in, artistEditInvalid()
		}
		in.Revision = rev
		names, ok := fields["names"].([]any)
		if !ok || len(names) < 2 || len(names) > 30 {
			return in, artistEditInvalid()
		}
		seen := map[string]bool{}
		for _, v := range names {
			n, ok := v.(string)
			if !ok {
				return in, artistEditInvalid()
			}
			n = documentStrip(n)
			if n == "" || utf8.RuneCountInString(n) > 500 || seen[normalized(n)] {
				return in, artistEditInvalid()
			}
			seen[normalized(n)] = true
			in.Names = append(in.Names, n)
		}
		return in, nil
	}
	count := 1
	if mode == "credits" {
		count = 2
	}
	if len(fields) != count {
		return in, artistEditInvalid()
	}
	expected, ok := fields["expected_version"]
	if !ok {
		return in, artistEditInvalid()
	}
	n, e := playlistInteger(expected)
	if e != nil || n.Sign() < 0 || !n.IsInt64() || n.Int64() > int64(^uint(0)>>1) {
		return in, artistEditInvalid()
	}
	in.Expected = int(n.Int64())
	if mode != "credits" {
		return in, nil
	}
	chosen, ok := fields["credits"]
	if !ok {
		return in, artistEditInvalid()
	}
	if chosen == nil {
		return in, nil
	}
	credits, ok := chosen.([]any)
	if !ok || len(credits) > 100 {
		return in, artistEditInvalid()
	}
	out := []any{}
	roles := map[string]bool{"primary": true, "featured": true, "album": true, "composer": true, "lyricist": true, "remixer": true, "conductor": true}
	for _, v := range credits {
		credit, ok := v.(map[string]any)
		if !ok || len(credit) < 2 || len(credit) > 3 {
			return in, artistEditInvalid()
		}
		for k := range credit {
			if k != "name" && k != "role" && k != "musicbrainz_id" {
				return in, artistEditInvalid()
			}
		}
		name, ok := credit["name"].(string)
		if !ok || utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 500 {
			return in, artistEditInvalid()
		}
		name = documentStrip(name)
		if name == "" {
			return in, artistEditInvalid()
		}
		role, ok := credit["role"].(string)
		if !ok || !roles[role] {
			return in, artistEditInvalid()
		}
		var mbid any
		if id := credit["musicbrainz_id"]; id != nil {
			s, ok := id.(string)
			if !ok {
				return in, artistEditInvalid()
			}
			id, e := tracksUUID(s)
			if e != nil {
				return in, artistEditInvalid()
			}
			mbid = id
		}
		out = append(out, map[string]any{"name": name, "role": role, "musicbrainz_id": mbid})
	}
	in.Credits = out
	return in, nil
}

type artistEditAsset struct {
	ID, Library, Track string
	Tags, Raw          map[string]any
	Index              *scanArtistIndexRow
	Policy             artistNamePolicy
}

func readArtistEditAsset(ctx context.Context, tx pgx.Tx, actor principal, id string, locked bool) (artistEditAsset, error) {
	a := artistEditAsset{ID: id}
	if locked {
		if e := artistLockLibraries(ctx, tx, actor, []string{id}); e != nil {
			return a, e
		}
	}
	query := `SELECT library_id,release_track_id,tags,raw_tags FROM file_assets WHERE id=$1 AND library_id=ANY($2::varchar[])`
	if locked {
		query += ` FOR UPDATE`
	}
	var tags, raw []byte
	e := tx.QueryRow(ctx, query, id, actor.Libraries).Scan(&a.Library, &a.Track, &tags, &raw)
	if errors.Is(e, pgx.ErrNoRows) {
		return a, preferenceMissing(false)
	}
	if e != nil {
		return a, e
	}
	if e = tracksDecode(tags, &a.Tags); e != nil {
		return a, e
	}
	if e = tracksDecode(raw, &a.Raw); e != nil {
		return a, e
	}
	query = `SELECT source_hash,"values",file_credits,override,version FROM artist_indexes WHERE asset_id=$1`
	if locked {
		query += ` FOR UPDATE`
	}
	old := &scanArtistIndexRow{}
	var values, file, override []byte
	e = tx.QueryRow(ctx, query, id).Scan(&old.SourceHash, &values, &file, &override, &old.Version)
	if errors.Is(e, pgx.ErrNoRows) {
		return a, nil
	}
	if e != nil {
		return a, e
	}
	for _, part := range []struct {
		raw []byte
		dst any
	}{{values, &old.Values}, {file, &old.FileCredits}, {override, &old.Override}} {
		if len(part.raw) > 0 {
			if !documentJSONUnicode(part.raw) {
				return a, errors.New("invalid stored artist Unicode")
			}
			if e = tracksDecode(part.raw, part.dst); e != nil {
				return a, e
			}
		}
	}
	a.Index = old
	return a, nil
}

// Scanners commit library state before source rows. Use that same lock order
// for edits; a library revision bump after locking a file can otherwise deadlock.
func artistLockLibraries(ctx context.Context, tx pgx.Tx, actor principal, ids []string) error {
	rows, e := tx.Query(ctx, `SELECT l.id FROM libraries l WHERE l.id=ANY($1::varchar[]) AND l.id IN (SELECT library_id FROM file_assets WHERE id=ANY($2::varchar[])) ORDER BY l.id FOR UPDATE`, actor.Libraries, ids)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

// Manual edits preserve the stored file-credit snapshot. Evidence is separate
// and must still belong to the current source metadata. No music file is opened.
func artistEditedIndex(a artistEditAsset, in artistEditInput, mode string, evidence any, resolution *scanLocalArtistResolution) (*scanArtistIndexRow, bool, error) {
	old := a.Index
	if mode == "credits" && old != nil && reflect.DeepEqual(old.Override, in.Credits) {
		return old, false, nil
	}
	prior := 0
	if old != nil {
		prior = old.Version
	}
	if in.Expected != prior {
		return nil, false, artistEditConflict()
	}
	metadata, e := scanArtistHash([]any{a.Tags, a.Raw})
	if e != nil {
		return nil, false, e
	}
	saved := evidence
	if mode == "credits" && old != nil {
		saved = old.FileCredits["evidence"]
	}
	if m, ok := saved.(map[string]any); !ok || len(m) == 0 || m["source_hash"] != metadata {
		saved = nil
	}
	hash, e := scanArtistSourceHash(a.Tags, a.Raw, saved)
	if e != nil {
		return nil, false, e
	}
	credits, issues, e := scanParseArtists(a.Tags, a.Raw, a.Policy)
	if e != nil {
		return nil, false, e
	}
	file := map[string]any{"credits": scanArtistCopy(credits), "issues": scanArtistCopy(issues)}
	var chosen any
	if old != nil {
		chosen = scanArtistCopy(old.Override)
	}
	if mode == "credits" {
		chosen = scanArtistCopy(in.Credits)
		if old != nil && !(in.Credits == nil && a.Policy.Version > 0) {
			hash = old.SourceHash
			file = scanArtistCopy(old.FileCredits).(map[string]any)
			credits = file["credits"].([]any)
			issues = file["issues"].([]any)
		}
	}
	if saved != nil {
		file["evidence"] = scanArtistCopy(saved)
	} else {
		delete(file, "evidence")
	}
	if chosen != nil {
		credits = []any{}
		issues = []any{}
		positions := map[string]int{}
		for _, c := range chosen.([]any) {
			v := scanArtistCopy(c).(map[string]any)
			role := v["role"].(string)
			v["source"], v["position"] = "manual", positions[role]
			positions[role]++
			credits = append(credits, v)
		}
	} else if saved != nil {
		external := saved.(map[string]any)["credits"].([]any)
		roles := map[string]bool{}
		for _, c := range external {
			roles[c.(map[string]any)["role"].(string)] = true
		}
		joined := []any{}
		for _, c := range credits {
			if !roles[c.(map[string]any)["role"].(string)] {
				joined = append(joined, c)
			}
		}
		joined = append(joined, scanArtistCopy(external).([]any)...)
		credits = joined
		positions := map[string]int{}
		for _, c := range credits {
			v := c.(map[string]any)
			role := v["role"].(string)
			v["position"] = positions[role]
			positions[role]++
		}
	} else if resolution != nil {
		resolved := []any{}
		positions := map[string]int{}
		for _, c := range credits {
			v := c.(map[string]any)
			name, role := v["name"].(string), v["role"].(string)
			parts := []string{name}
			if v["musicbrainz_id"] == nil && v["source"] != "artists_tag" && !resolution.literal[normalized(name)] && !a.Policy.literal(name) {
				parts = scanLocalArtistParts(name, resolution.known)
			}
			for _, name := range parts {
				next := scanArtistCopy(v).(map[string]any)
				ident := v["musicbrainz_id"]
				if ident == nil && !scanArtistHasIDMismatch(issues, role) {
					if id := resolution.identified[normalized(name)]; id != "" {
						ident = id
					}
				}
				source := v["source"]
				if len(parts) > 1 {
					source = "split_tag"
				}
				if ident != nil && v["musicbrainz_id"] == nil {
					source = "identified_name"
				}
				next["name"], next["musicbrainz_id"], next["source"], next["position"] = name, ident, source, positions[role]
				positions[role]++
				resolved = append(resolved, next)
			}
		}
		credits = resolved
	}
	for _, c := range credits {
		v := c.(map[string]any)
		v["id"] = scanArtistIdentity(v["name"].(string), v["musicbrainz_id"])
	}
	values := scanLocalArtistProject(credits, a.Tags, issues)
	if saved != nil {
		values["artist_evidence"] = scanArtistCopy(saved.(map[string]any)["evidence"])
	}
	if mode != "credits" && old != nil {
		before, e := scanArtistHash([]any{old.Values, old.FileCredits})
		if e != nil {
			return nil, false, e
		}
		after, e := scanArtistHash([]any{values, file})
		if e != nil {
			return nil, false, e
		}
		if before == after {
			return old, false, nil
		}
	}
	return &scanArtistIndexRow{SourceHash: hash, Values: values, FileCredits: file, Override: chosen, Version: prior + 1}, true, nil
}

func artistIndexData(row *scanArtistIndexRow) map[string]any {
	result := map[string]any{"version": row.Version, "manual": row.Override != nil}
	for k, v := range row.Values {
		result[k] = v
	}
	return result
}

func storeArtistEdit(ctx context.Context, tx pgx.Tx, a artistEditAsset, next *scanArtistIndexRow) error {
	values, e := json.Marshal(next.Values)
	if e != nil {
		return e
	}
	file, e := json.Marshal(next.FileCredits)
	if e != nil {
		return e
	}
	override, e := json.Marshal(next.Override)
	if e != nil {
		return e
	}
	if a.Index == nil {
		_, e = tx.Exec(ctx, `INSERT INTO artist_indexes(asset_id,source_hash,"values",file_credits,override,version) VALUES($1,$2,$3::json,$4::json,$5::json,$6)`, a.ID, next.SourceHash, string(values), string(file), string(override), next.Version)
	} else {
		command, err := tx.Exec(ctx, `UPDATE artist_indexes SET source_hash=$2,"values"=$3::json,file_credits=$4::json,override=$5::json,version=$6 WHERE asset_id=$1 AND version=$7`, a.ID, next.SourceHash, string(values), string(file), string(override), next.Version, a.Index.Version)
		e = err
		if e == nil && command.RowsAffected() != 1 {
			return artistEditConflict()
		}
	}
	if e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, `DELETE FROM track_artists WHERE asset_id=$1`, a.ID); e != nil {
		return e
	}
	for _, c := range next.Values["artist_credits"].([]any) {
		v := c.(map[string]any)
		name := v["name"].(string)
		if _, e = tx.Exec(ctx, `INSERT INTO artists(id,name,name_key,musicbrainz_id) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, v["id"], name, normalized(name), v["musicbrainz_id"]); e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, `INSERT INTO track_artists(asset_id,role,position,release_track_id,artist_id,credited_name,name_key,source) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, a.ID, v["role"], v["position"], a.Track, v["id"], name, normalized(name), v["source"]); e != nil {
			return e
		}
	}
	if e = scanRefreshCatalog(ctx, tx, a.ID, a.Tags); e != nil {
		return e
	}
	_, e = tx.Exec(ctx, `UPDATE libraries SET catalog_revision=catalog_revision+1 WHERE id=$1`, a.Library)
	return e
}

func (s *server) artistCreditRequest(ctx context.Context, auth, id, mode string, in artistEditInput) (any, error) {
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	var actor principal
	if mode == "read" {
		actor, e = s.authenticate(ctx, tx, auth)
	} else {
		actor, e = s.authenticateAdmin(ctx, tx, auth)
	}
	if e != nil {
		return nil, e
	}
	a, e := readArtistEditAsset(ctx, tx, actor, id, mode != "read")
	if e != nil {
		return nil, e
	}
	if mode != "read" || a.Index == nil {
		a.Policy, e = readArtistNamePolicy(ctx, tx, a.Library)
		if e != nil {
			return nil, e
		}
	}
	row := a.Index
	if mode == "read" {
		if row == nil {
			credits, issues, err := scanParseArtists(a.Tags, a.Raw, a.Policy)
			if err != nil {
				return nil, err
			}
			for _, v := range credits {
				c := v.(map[string]any)
				c["id"] = scanArtistIdentity(c["name"].(string), c["musicbrainz_id"])
			}
			row = &scanArtistIndexRow{Values: scanLocalArtistProject(credits, a.Tags, issues)}
		}
	} else {
		var resolution *scanLocalArtistResolution
		if mode == "credits" && in.Credits == nil {
			v, _, err := scanLocalResolutionContext(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			resolution = &v
		}
		var changed bool
		row, changed, e = artistEditedIndex(a, in, mode, nil, resolution)
		if e != nil {
			return nil, e
		}
		if changed {
			if e = storeArtistEdit(ctx, tx, a, row); e != nil {
				return nil, e
			}
			if _, e = tx.Exec(ctx, `UPDATE playback_sessions SET version=version+1,queue_version=queue_version+1`); e != nil {
				return nil, e
			}
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, e
	}
	return artistIndexData(row), nil
}

func artistSplitTargets(ctx context.Context, tx pgx.Tx, actor principal, id string) ([]string, error) {
	rows, e := tx.Query(ctx, `SELECT DISTINCT f.id FROM file_assets f JOIN track_artists a ON a.asset_id=f.id JOIN libraries l ON l.id=f.library_id WHERE a.artist_id=$1 AND f.library_id=ANY($2::varchar[]) AND f.status='available' AND l.status NOT IN ('unavailable','not_scanned') ORDER BY f.id`, id, actor.Libraries)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return nil, e
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
func artistSplitRevision(ctx context.Context, tx pgx.Tx, ids []string) (string, error) {
	rows, e := tx.Query(ctx, `SELECT asset_id,source_hash,version FROM artist_indexes WHERE asset_id=ANY($1::varchar[]) ORDER BY asset_id`, ids)
	if e != nil {
		return "", e
	}
	defer rows.Close()
	values := []any{}
	for rows.Next() {
		var id, hash string
		var version int
		if e = rows.Scan(&id, &hash, &version); e != nil {
			return "", e
		}
		values = append(values, []any{id, hash, version})
	}
	if e = rows.Err(); e != nil {
		return "", e
	}
	return scanArtistHash(values)
}

const (
	artistSplitPreviewSize = 20
	artistSplitPlanVersion = 2
)

func (s *server) artistSplitRequest(ctx context.Context, auth, id string, in *artistEditInput, previewOffset *int) (any, error) {
	write := in != nil && previewOffset == nil
	options := pgx.TxOptions{}
	if !write {
		options.IsoLevel, options.AccessMode = pgx.RepeatableRead, pgx.ReadOnly
	}
	tx, e := s.pool.BeginTx(ctx, options)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	actor, e := s.authenticateAdmin(ctx, tx, auth)
	if e != nil {
		return nil, e
	}
	if write && in.PreviewRevision == "" {
		return nil, &coreHTTPError{422, "아티스트 분리 미리보기를 먼저 확인해 주세요."}
	}
	aid, e := artistTarget(ctx, tx, id)
	if e != nil {
		return nil, e
	}
	// Serialize competing splits of an artist before resolving the target set.
	// Source locks remain in ID order, shared with scanner/manual edits.
	if write {
		if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "artist-split:"+aid); e != nil {
			return nil, e
		}
	}
	ids, e := artistSplitTargets(ctx, tx, actor, aid)
	if e != nil {
		return nil, e
	}
	if len(ids) == 0 {
		if in != nil {
			return nil, artistEditConflict()
		}
		return nil, &coreHTTPError{404, "아티스트를 찾을 수 없습니다."}
	}
	if write {
		if e = artistLockLibraries(ctx, tx, actor, ids); e != nil {
			return nil, e
		}
		rows, err := tx.Query(ctx, `SELECT id FROM file_assets WHERE id=ANY($1::varchar[]) ORDER BY id FOR UPDATE`, ids)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		current, err := artistSplitTargets(ctx, tx, actor, aid)
		if err != nil {
			return nil, err
		}
		if !reflect.DeepEqual(ids, current) {
			return nil, artistEditConflict()
		}
	}
	revision, e := artistSplitRevision(ctx, tx, ids)
	if e != nil {
		return nil, e
	}
	if in == nil {
		rows, err := tx.Query(ctx, `SELECT DISTINCT credited_name FROM track_artists WHERE artist_id=$1 AND asset_id=ANY($2::varchar[]) ORDER BY credited_name`, aid, ids)
		if err != nil {
			return nil, err
		}
		names := []string{}
		for rows.Next() {
			var name string
			if err = rows.Scan(&name); err != nil {
				rows.Close()
				return nil, err
			}
			names = append(names, name)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		sort.Strings(names)
		if e = tx.Commit(ctx); e != nil {
			return nil, e
		}
		return map[string]any{"tracks": len(ids), "names": names, "revision": revision}, nil
	}
	if revision != in.Revision {
		return nil, artistEditConflict()
	}
	resolution, _, e := scanLocalResolutionContext(ctx, tx, "")
	if e != nil {
		return nil, e
	}
	artists := make([]map[string]any, 0, len(in.Names))
	identities := make([]any, 0, len(in.Names))
	seen := make(map[string]bool, len(in.Names))
	for _, name := range in.Names {
		var mbid any
		if ident := resolution.identified[normalized(name)]; ident != "" {
			mbid = ident
		}
		identity := scanArtistIdentity(name, mbid)
		if seen[identity] {
			return nil, &coreHTTPError{422, "서로 다른 이름이 같은 아티스트로 연결됩니다. 분리할 이름을 확인해 주세요."}
		}
		seen[identity] = true
		artists = append(artists, map[string]any{"id": identity, "name": name, "musicbrainz_id": mbid})
		identities = append(identities, []any{name, mbid})
	}
	previewRevision, e := scanArtistHash([]any{artistSplitPlanVersion, aid, revision, identities})
	if e != nil {
		return nil, e
	}
	if in.PreviewRevision != "" && in.PreviewRevision != previewRevision {
		return nil, artistEditConflict()
	}

	targets := ids
	if previewOffset != nil {
		offset := min(*previewOffset, len(ids))
		targets = ids[offset:min(offset+artistSplitPreviewSize, len(ids))]
	}
	items := make([]map[string]any, 0)
	for _, id := range targets {
		a, err := readArtistEditAsset(ctx, tx, actor, id, write)
		if err != nil {
			return nil, err
		}
		next, changed, err := planArtistSplit(a, aid, artists)
		if err != nil {
			return nil, err
		}
		if !write {
			title, _ := a.Tags["title"].(string)
			items = append(items, map[string]any{
				"id": id, "title": title, "manual": a.Index.Override != nil,
				"before": a.Index.Values["artist_credits"], "after": next.Values["artist_credits"],
			})
		} else if changed {
			if err = storeArtistEdit(ctx, tx, a, next); err != nil {
				return nil, err
			}
		}
	}
	if !write {
		if e = tx.Commit(ctx); e != nil {
			return nil, e
		}
		return map[string]any{"total": len(ids), "items": items, "page_size": artistSplitPreviewSize, "preview_revision": previewRevision}, nil
	}
	if _, e = tx.Exec(ctx, `UPDATE playback_sessions SET version=version+1,queue_version=queue_version+1`); e != nil {
		return nil, e
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, e
	}
	refs := make([]map[string]any, 0, len(artists))
	for _, artist := range artists {
		refs = append(refs, map[string]any{"id": artist["id"], "name": artist["name"]})
	}
	return map[string]any{"tracks": len(ids), "artists": refs}, nil
}

func planArtistSplit(a artistEditAsset, artistID string, artists []map[string]any) (*scanArtistIndexRow, bool, error) {
	if a.Index == nil {
		return nil, false, artistEditConflict()
	}
	credits, ok := a.Index.Values["artist_credits"].([]any)
	if !ok {
		return nil, false, errors.New("invalid stored artist credits")
	}
	type creditKey struct{ role, id string }
	occupied := make(map[creditKey]bool, len(credits))
	for _, item := range credits {
		credit := item.(map[string]any)
		id := credit["id"].(string)
		if id != artistID {
			occupied[creditKey{credit["role"].(string), id}] = true
		}
	}
	chosen := make([]any, 0, len(credits))
	for _, item := range credits {
		credit := item.(map[string]any)
		role := credit["role"].(string)
		if credit["id"] == artistID {
			for _, artist := range artists {
				key := creditKey{role, artist["id"].(string)}
				if occupied[key] {
					continue
				}
				occupied[key] = true
				chosen = append(chosen, map[string]any{"name": artist["name"], "role": role, "musicbrainz_id": artist["musicbrainz_id"]})
			}
		} else {
			chosen = append(chosen, map[string]any{"name": credit["name"], "role": role, "musicbrainz_id": credit["musicbrainz_id"]})
		}
	}
	if len(chosen) > 100 {
		return nil, false, &coreHTTPError{422, "한 곡의 참여자는 100명까지 지정할 수 있습니다."}
	}
	return artistEditedIndex(a, artistEditInput{Expected: a.Index.Version, Credits: chosen}, "credits", nil, nil)
}

func (s *server) serveArtistEdits(w http.ResponseWriter, r *http.Request) bool {
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	mode, id := "", ""
	var previewOffset *int
	if len(p) == 4 && p[0] == "api" && p[1] == "assets" {
		if p[3] == "artists" {
			switch r.Method {
			case http.MethodGet:
				mode = "read"
			case http.MethodPut:
				mode = "credits"
			default:
				return s.rejectCoreMethod(w, r, "GET, PUT")
			}
		}
		if p[3] == "artist-evidence" {
			if r.Method != http.MethodDelete {
				return s.rejectCoreMethod(w, r, "DELETE")
			}
			mode = "evidence"
		}
		id = p[2]
	} else if len(p) == 5 && p[0] == "api" && p[1] == "browse" && p[2] == "artists" && (p[4] == "split" || p[4] == "split-preview") {
		if p[4] == "split-preview" {
			if r.Method != http.MethodPost {
				return s.rejectCoreMethod(w, r, "POST")
			}
			values, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				return s.rejectCoreValidationLimit(w, r, nil, true, 256*1024)
			}
			offset := 0
			if rawOffset := values.Get("offset"); values.Has("offset") {
				var err error
				offset, err = strconv.Atoi(rawOffset)
				if err != nil || offset < 0 {
					return s.rejectCoreValidationLimit(w, r, nil, true, 256*1024)
				}
			}
			previewOffset = &offset
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			return s.rejectCoreMethod(w, r, "GET, POST")
		}
		mode = "split"
		id = p[3]
	}
	if mode == "" {
		return false
	}
	var e error
	var raw []byte
	var in artistEditInput
	if r.Method != http.MethodGet {
		var ok bool
		raw, ok = readCoreJSONBodyLimit(r, 256*1024)
		if !ok {
			e = artistEditInvalid()
		} else {
			in, e = parseArtistEdit(raw, mode)
		}
		if e != nil {
			return s.rejectCoreValidationLimit(w, r, raw, true, 256*1024)
		}
	}
	id, e = tracksUUID(id)
	if e != nil {
		return s.rejectCoreValidationLimit(w, r, raw, mode != "read", 256*1024)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	var result any
	if mode == "split" {
		var input *artistEditInput
		if r.Method == http.MethodPost {
			input = &in
		}
		result, e = s.artistSplitRequest(ctx, r.Header.Get("Authorization"), id, input, previewOffset)
	} else {
		result, e = s.artistCreditRequest(ctx, r.Header.Get("Authorization"), id, mode, in)
	}
	if e != nil {
		writeCoreFailure(w, r, e, "아티스트 정보를 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
