package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const artistPreviewBytes = 2 * 1024 * 1024

type artistResolveSnapshot struct {
	actor     principal
	id        string
	targets   []string
	albums    [][]artistEditAsset
	oversized []string
}
type artistEvidencePreview struct {
	at                time.Time
	digest, artist    string
	libraries         []string
	rows              []any
	unresolved, bytes int
}
type artistPreviewCache struct {
	mu      sync.Mutex
	entries map[string]artistEvidencePreview
	order   []string
	bytes   int
}

func artistLibrarySnapshot(actor principal) []string {
	libs := append([]string{}, actor.Libraries...)
	sort.Strings(libs)
	return libs
}
func (c *artistPreviewCache) remove(token string) {
	if v, ok := c.entries[token]; ok {
		c.bytes -= v.bytes
		delete(c.entries, token)
	}
	for i, t := range c.order {
		if t == token {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}
func (c *artistPreviewCache) save(token string, preview artistEvidencePreview) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]artistEvidencePreview{}
	}
	for _, t := range append([]string{}, c.order...) {
		if time.Since(c.entries[t].at) > 15*time.Minute {
			c.remove(t)
		}
	}
	c.entries[token] = preview
	c.order = append(c.order, token)
	c.bytes += preview.bytes
	for len(c.order) > 8 || c.bytes > artistPreviewBytes {
		c.remove(c.order[0])
	}
}
func (c *artistPreviewCache) load(token string) (artistEvidencePreview, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[token]
	if !ok || time.Since(v.at) > 15*time.Minute {
		c.remove(token)
		return artistEvidencePreview{}, false
	}
	return v, true
}
func (c *artistPreviewCache) consume(token string) { c.mu.Lock(); defer c.mu.Unlock(); c.remove(token) }

func artistResolveTargets(ctx context.Context, tx pgx.Tx, actor principal, artist string) ([]string, error) {
	// artist_assets resolves the canonical artist once more in the Python API.
	target, e := artistTarget(ctx, tx, artist)
	if e != nil {
		return nil, e
	}
	rows, e := tx.Query(ctx, `SELECT DISTINCT f.id FROM file_assets f JOIN track_artists a ON a.asset_id=f.id JOIN libraries l ON l.id=f.library_id WHERE a.artist_id=$1 AND a.role IN ('primary','featured','album','composer','lyricist','remixer','conductor') AND f.library_id=ANY($2::varchar[]) AND f.status='available' AND NOT f.catalog_duplicate AND l.status NOT IN ('unavailable','not_scanned') ORDER BY f.id LIMIT 301`, target, actor.Libraries)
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
func artistResolveTooLarge() error {
	return &coreHTTPError{422, "한 번에 12앨범·300곡까지 확인합니다. 앨범별로 확인하세요."}
}
func (s *server) artistResolveSnapshot(ctx context.Context, auth, id string) (artistResolveSnapshot, error) {
	snap := artistResolveSnapshot{}
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return snap, e
	}
	defer tx.Rollback(ctx)
	snap.actor, e = s.authenticateAdmin(ctx, tx, auth)
	if e != nil {
		return snap, e
	}
	snap.id, e = artistTarget(ctx, tx, id)
	if e != nil {
		return snap, e
	}
	snap.targets, e = artistResolveTargets(ctx, tx, snap.actor, snap.id)
	if e != nil {
		return snap, e
	}
	if len(snap.targets) == 0 {
		return snap, &coreHTTPError{404, "아티스트를 찾을 수 없습니다."}
	}
	if len(snap.targets) > 300 {
		return snap, artistResolveTooLarge()
	}
	rows, e := tx.Query(ctx, `SELECT DISTINCT r.release_id FROM release_tracks r JOIN file_assets f ON f.release_track_id=r.id WHERE f.id=ANY($1::varchar[]) ORDER BY r.release_id LIMIT 13`, snap.targets)
	if e != nil {
		return snap, e
	}
	albums := []string{}
	for rows.Next() {
		var album string
		if e = rows.Scan(&album); e != nil {
			rows.Close()
			return snap, e
		}
		albums = append(albums, album)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return snap, e
	}
	if len(albums) > 12 {
		return snap, artistResolveTooLarge()
	}
	target := map[string]bool{}
	for _, id := range snap.targets {
		target[id] = true
	}
	size := 0
	for _, album := range albums {
		rows, e = tx.Query(ctx, `SELECT f.id,f.library_id,f.release_track_id,f.tags,f.raw_tags,i.source_hash,i."values",i.file_credits,i.override,i.version FROM file_assets f JOIN release_tracks r ON r.id=f.release_track_id LEFT JOIN artist_indexes i ON i.asset_id=f.id WHERE r.release_id=$1 AND f.library_id=ANY($2::varchar[]) AND f.status='available' AND NOT f.catalog_duplicate ORDER BY f.id LIMIT 301`, album, snap.actor.Libraries)
		if e != nil {
			return snap, e
		}
		group := []artistEditAsset{}
		for rows.Next() {
			var a artistEditAsset
			var tags, raw, values, file, override []byte
			var hash *string
			var version *int
			if e = rows.Scan(&a.ID, &a.Library, &a.Track, &tags, &raw, &hash, &values, &file, &override, &version); e != nil {
				rows.Close()
				return snap, e
			}
			for _, part := range []struct {
				raw []byte
				dst any
			}{{tags, &a.Tags}, {raw, &a.Raw}} {
				if e = tracksDecode(part.raw, part.dst); e != nil {
					rows.Close()
					return snap, e
				}
			}
			if target[a.ID] && version != nil && hash != nil {
				a.Index = &scanArtistIndexRow{SourceHash: *hash, Version: *version}
				for _, part := range []struct {
					raw []byte
					dst any
				}{{values, &a.Index.Values}, {file, &a.Index.FileCredits}, {override, &a.Index.Override}} {
					if len(part.raw) > 0 {
						if e = tracksDecode(part.raw, part.dst); e != nil {
							rows.Close()
							return snap, e
						}
					}
				}
			}
			size += len(tags) + len(raw) + len(values) + len(file) + len(override)
			if size > 8*1024*1024 {
				rows.Close()
				return snap, &coreHTTPError{422, "확인할 정보가 너무 많습니다."}
			}
			group = append(group, a)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return snap, e
		}
		if len(group) > 300 {
			for _, a := range group {
				if target[a.ID] {
					snap.oversized = append(snap.oversized, a.ID)
				}
			}
			continue
		}
		snap.albums = append(snap.albums, group)
	}
	if e = tx.Commit(ctx); e != nil {
		return snap, e
	}
	return snap, nil
}

func artistPreviewStale() error {
	return &coreHTTPError{409, "확인 결과나 곡 정보가 변경됐습니다. 다시 확인하세요."}
}
func (s *server) artistResolvePreview(ctx context.Context, auth, id, hint string) (any, error) {
	snap, e := s.artistResolveSnapshot(ctx, auth, id)
	if e != nil {
		return nil, e
	}
	if e = s.artistMetadata.acquire(); e != nil {
		return nil, e
	}
	defer s.artistMetadata.release()
	fetch := s.artistMetadata.evidenceFetch(ctx)
	proposed := []any{}
	unresolved := len(snap.oversized)
	target := map[string]bool{}
	for _, id := range snap.targets {
		target[id] = true
	}
	for _, group := range snap.albums {
		raw := []any{}
		for _, a := range group {
			raw = append(raw, map[string]any{"id": a.ID, "tags": a.Tags, "raw_tags": a.Raw})
		}
		found, err := artistProposalsForAlbum(raw, fetch, hint)
		if err != nil {
			for _, a := range group {
				if target[a.ID] {
					unresolved++
				}
			}
			continue
		}
		byID := map[string]map[string]any{}
		for _, v := range found {
			p := artistMap(v)
			byID[artistString(p["asset_id"])] = p
		}
		for _, a := range group {
			if !target[a.ID] || a.Index != nil && a.Index.Override != nil {
				continue
			}
			p := byID[a.ID]
			if p == nil {
				unresolved++
				continue
			}
			version := 0
			before := any([]any{})
			if a.Index != nil {
				version = a.Index.Version
				if v := a.Index.Values["artist_credits"]; v != nil {
					before = v
				}
			}
			hash, err := scanArtistHash([]any{a.Tags, a.Raw})
			if err != nil {
				return nil, err
			}
			evidence := scanArtistCopy(artistMap(p["evidence"])).(map[string]any)
			evidence["match_confidence"] = p["confidence"]
			title := a.Tags["title"]
			if !tracksTruth(title) {
				title = ""
			}
			proposed = append(proposed, map[string]any{"asset_id": a.ID, "title": title, "expected_version": version, "source_hash": hash, "credits": p["credits"], "evidence": evidence, "before": before})
		}
	}
	// Release the PostgreSQL lease before any public request, then validate
	// current authority and source revisions before issuing a usable preview.
	fresh, e := s.artistResolveSnapshot(ctx, auth, id)
	if e != nil {
		return nil, e
	}
	if fresh.id != snap.id || fresh.actor.Digest != snap.actor.Digest || !reflect.DeepEqual(artistLibrarySnapshot(fresh.actor), artistLibrarySnapshot(snap.actor)) || !reflect.DeepEqual(fresh.targets, snap.targets) {
		return nil, artistPreviewStale()
	}
	current := map[string]artistEditAsset{}
	for _, group := range fresh.albums {
		for _, a := range group {
			current[a.ID] = a
		}
	}
	for _, v := range proposed {
		p := artistMap(v)
		a, ok := current[artistString(p["asset_id"])]
		if !ok {
			return nil, artistPreviewStale()
		}
		hash, err := scanArtistHash([]any{a.Tags, a.Raw})
		if err != nil {
			return nil, err
		}
		version := 0
		if a.Index != nil {
			version = a.Index.Version
			if a.Index.Override != nil {
				return nil, artistPreviewStale()
			}
		}
		if hash != p["source_hash"] || version != p["expected_version"] {
			return nil, artistPreviewStale()
		}
	}
	secret := make([]byte, 24)
	if _, e = rand.Read(secret); e != nil {
		return nil, e
	}
	token := base64.RawURLEncoding.EncodeToString(secret)
	result := map[string]any{"token": token, "artist_id": id, "canonical_artist_id": snap.id, "proposals": proposed, "unresolved": unresolved, "tracks": len(snap.targets)}
	encoded, e := json.Marshal(result)
	if e != nil {
		return nil, e
	}
	if len(encoded) > artistPreviewBytes {
		return nil, &coreHTTPError{422, "확인할 정보가 너무 많습니다."}
	}
	// Cache owns an immutable deep copy. HTTP encoding and an overlapping
	// apply cannot mutate the saved verification envelope.
	var decoded map[string]any
	if e = tracksDecode(encoded, &decoded); e != nil {
		return nil, e
	}
	saved := decoded["proposals"].([]any)
	s.artistMetadata.previews.save(token, artistEvidencePreview{at: time.Now(), digest: snap.actor.Digest, artist: snap.id, libraries: artistLibrarySnapshot(snap.actor), rows: saved, unresolved: unresolved, bytes: len(encoded)})
	return result, nil
}
func (s *server) artistResolveApply(ctx context.Context, auth, id, token string) (any, error) {
	tx, e := s.pool.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	actor, e := s.authenticateAdmin(ctx, tx, auth)
	if e != nil {
		return nil, e
	}
	saved, ok := s.artistMetadata.previews.load(token)
	if !ok {
		return nil, artistPreviewStale()
	}
	aid, e := artistTarget(ctx, tx, id)
	if e != nil {
		return nil, e
	}
	if aid != saved.artist || actor.Digest != saved.digest || !reflect.DeepEqual(artistLibrarySnapshot(actor), saved.libraries) {
		return nil, artistPreviewStale()
	}
	ids := []string{}
	for _, v := range saved.rows {
		ids = append(ids, artistString(artistMap(v)["asset_id"]))
	}
	sort.Strings(ids)
	// Per-token and artist split fences serialize competing all-or-nothing
	// applies. Library -> source -> index ordering also matches the scanner.
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "artist-preview:"+token); e != nil {
		return nil, e
	}
	if _, ok = s.artistMetadata.previews.load(token); !ok {
		return nil, artistPreviewStale()
	}
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "artist-split:"+aid); e != nil {
		return nil, e
	}
	if e = artistLockLibraries(ctx, tx, actor, ids); e != nil {
		return nil, e
	}
	assets := map[string]artistEditAsset{}
	for _, id := range ids {
		a, err := readArtistEditAsset(ctx, tx, actor, id, true)
		if err != nil {
			return nil, err
		}
		var status, libraryStatus string
		var duplicate bool
		if e = tx.QueryRow(ctx, `SELECT f.status,f.catalog_duplicate,l.status FROM file_assets f JOIN libraries l ON l.id=f.library_id WHERE f.id=$1`, id).Scan(&status, &duplicate, &libraryStatus); e != nil {
			return nil, e
		}
		if status != "available" || duplicate || libraryStatus == "unavailable" || libraryStatus == "not_scanned" {
			return nil, artistPreviewStale()
		}
		assets[id] = a
	}
	currentArtist, e := artistTarget(ctx, tx, id)
	if e != nil {
		return nil, e
	}
	if currentArtist != saved.artist {
		return nil, artistPreviewStale()
	}
	for _, v := range saved.rows {
		p := artistMap(v)
		a := assets[artistString(p["asset_id"])]
		version := 0
		if a.Index != nil {
			version = a.Index.Version
			if a.Index.Override != nil {
				return nil, artistPreviewStale()
			}
		}
		expected, validation := playlistInteger(p["expected_version"])
		hash, err := scanArtistHash([]any{a.Tags, a.Raw})
		if err != nil {
			return nil, err
		}
		if validation != nil || !expected.IsInt64() || int64(version) != expected.Int64() || hash != p["source_hash"] {
			return nil, artistPreviewStale()
		}
	}
	changed := 0
	policies := map[string]artistNamePolicy{}
	for _, v := range saved.rows {
		p := artistMap(v)
		a := assets[artistString(p["asset_id"])]
		version := 0
		if a.Index != nil {
			version = a.Index.Version
		}
		policy, loaded := policies[a.Library]
		if !loaded {
			var err error
			policy, err = readArtistNamePolicy(ctx, tx, a.Library)
			if err != nil {
				return nil, err
			}
			policies[a.Library] = policy
		}
		a.Policy = policy
		evidence := map[string]any{"source_hash": p["source_hash"], "credits": p["credits"], "evidence": p["evidence"]}
		next, didChange, err := artistEditedIndex(a, artistEditInput{Expected: version}, "evidence", evidence, nil)
		if err != nil {
			return nil, err
		}
		if didChange {
			if e = storeArtistEdit(ctx, tx, a, next); e != nil {
				return nil, e
			}
			changed++
		}
	}
	if changed > 0 {
		if _, e = tx.Exec(ctx, `UPDATE playback_sessions SET version=version+1,queue_version=queue_version+1`); e != nil {
			return nil, e
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, e
	}
	s.artistMetadata.previews.consume(token)
	return map[string]any{"changed": changed, "unresolved": saved.unresolved}, nil
}
func (s *server) serveArtistResolve(w http.ResponseWriter, r *http.Request) bool {
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(p) < 5 || len(p) > 6 || p[0] != "api" || p[1] != "browse" || p[2] != "artists" || p[4] != "resolve" || len(p) == 6 && p[5] != "apply" {
		return false
	}
	if r.Method != http.MethodPost {
		return s.rejectCoreMethod(w, r, "POST")
	}
	id, e := tracksUUID(p[3])
	apply := len(p) == 6
	raw, ok := readCoreJSONBodyLimit(r, 4096)
	original := raw
	var fields map[string]any
	chosen, token := "", ""
	if !apply && (len(raw) == 0 || string(raw) == "null") {
		raw = []byte(`{}`)
	}
	if !ok || !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil || len(fields) > 1 {
		e = artistEditInvalid()
	}
	if e == nil && apply {
		var valid bool
		token, valid = fields["token"].(string)
		if !valid || utf8.RuneCountInString(token) < 20 || utf8.RuneCountInString(token) > 100 {
			e = artistEditInvalid()
		}
	} else if e == nil {
		for k, v := range fields {
			if k != "release_id" {
				e = artistEditInvalid()
				break
			}
			if v != nil {
				s, ok := v.(string)
				if !ok {
					e = artistEditInvalid()
					break
				}
				chosen, e = tracksUUID(s)
			}
		}
	}
	if e != nil {
		return s.rejectCoreValidationLimit(w, r, original, true, 4096)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
	defer cancel()
	var result any
	if apply {
		result, e = s.artistResolveApply(ctx, r.Header.Get("Authorization"), id, token)
	} else {
		result, e = s.artistResolvePreview(ctx, r.Header.Get("Authorization"), id, chosen)
	}
	if e != nil {
		writeCoreFailure(w, r, e, "아티스트 확인 요청을 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
