package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/unicode/norm"
)

type legacyNavAsset struct{ ID, Path, Status, Size, Hash string }
type legacyNavMapping struct{ External, Asset, Method string }
type legacyNavSnapshot struct {
	Assets   []legacyNavAsset
	Mappings []legacyNavMapping
}
type legacyNavChange struct {
	Asset  string
	Songs  []map[string]any
	New    []legacyNavMapping
	Values map[string]any
}
type legacyNavPlan struct {
	Counts  map[string]int
	Changes []legacyNavChange
}

// PurePosixPath semantics: collapse dots/slashes, retain .. for rejection and
// distinguish the POSIX double-slash anchor before applying NFC to the key.
func legacyNavParts(raw string) (string, []string) {
	anchor := ""
	if strings.HasPrefix(raw, "/") {
		anchor = "/"
		if strings.HasPrefix(raw, "//") && !strings.HasPrefix(raw, "///") {
			anchor = "//"
		}
	}
	parts := []string{}
	for _, p := range strings.Split(raw, "/") {
		if p != "" && p != "." {
			parts = append(parts, p)
		}
	}
	return anchor, parts
}
func legacyNavPath(raw string) string {
	text := norm.NFC.String(strings.ReplaceAll(raw, "\\", "/"))
	a, p := legacyNavParts(text)
	if documentStrip(text) == "" || a != "" || len(p) == 0 {
		return ""
	}
	for _, x := range p {
		if x == ".." {
			return ""
		}
	}
	return strings.Join(p, "/")
}
func legacyNavSourcePath(raw, root string) string {
	a, p := legacyNavParts(strings.ReplaceAll(raw, "\\", "/"))
	if a != "" {
		ra, rp := legacyNavParts(root)
		if ra != a || root == "" || len(rp) > len(p) {
			return ""
		}
		for i, x := range rp {
			if x == ".." || x != p[i] {
				return ""
			}
		}
		p = p[len(rp):]
	}
	return legacyNavPath(strings.Join(p, "/"))
}
func legacyNavValues(song map[string]any) map[string]any {
	count, ok := song["playCount"]
	if !ok {
		count = json.Number("0")
	}
	return map[string]any{"favorite": tracksTruth(song["starred"]), "rating": song["userRating"], "navidrome_play_count": count, "navidrome_last_played": song["played"]}
}

func legacyNavSongPath(song map[string]any) string {
	value, exists := song["path"]
	if !exists {
		return ""
	}
	if value == nil {
		return "None"
	} // Python str(None) in the legacy path helper.
	return artistString(value)
}

// This is the original sync_state decision contract. Network verification runs
// against an immutable snapshot; no database lease is held by this function.
func legacyNavDecide(ctx context.Context, snapshot legacyNavSnapshot, songs []map[string]any, root string, verify bool, original func(context.Context, string, legacyNavAsset) (bool, error)) (legacyNavPlan, error) {
	plan := legacyNavPlan{Counts: map[string]int{"mapped": 0, "unmatched": 0, "ambiguous": 0, "states_updated": 0, "verified_aliases": 0, "state_conflicts": 0, "content_mismatches": 0, "navidrome_writes": 0}, Changes: []legacyNavChange{}}
	byPath := map[string][]legacyNavAsset{}
	byID := map[string]legacyNavAsset{}
	mappings := map[string]legacyNavMapping{}
	for _, a := range snapshot.Assets {
		byPath[legacyNavPath(a.Path)] = append(byPath[legacyNavPath(a.Path)], a)
		byID[a.ID] = a
	}
	for _, m := range snapshot.Mappings {
		mappings[m.External] = m
	}
	paths := map[string][]map[string]any{}
	pathOrder := []string{}
	for _, song := range songs {
		key := legacyNavSourcePath(legacyNavSongPath(song), root)
		if _, ok := paths[key]; !ok {
			pathOrder = append(pathOrder, key)
		}
		paths[key] = append(paths[key], song)
	}
	verified := map[string]legacyNavAsset{}
	blocked := map[string]bool{}
	for _, key := range pathOrder {
		group := paths[key]
		if key == "" || len(group) < 2 {
			continue
		}
		conflict, allMapped := false, true
		for _, song := range group {
			if !mixRecipeJSONEqual(legacyNavValues(song), legacyNavValues(group[0])) {
				conflict = true
			}
			if _, ok := mappings[artistString(song["id"])]; !ok {
				allMapped = false
			}
		}
		if conflict {
			for _, song := range group {
				blocked[artistString(song["id"])] = true
			}
			plan.Counts["state_conflicts"] += len(group)
			continue
		}
		if allMapped || !verify {
			continue
		}
		candidates := byPath[key]
		if len(candidates) != 1 || candidates[0].Status != "available" {
			continue
		}
		asset := candidates[0]
		wrongMapping := false
		for _, song := range group {
			if m, ok := mappings[artistString(song["id"])]; ok && m.Asset != asset.ID {
				wrongMapping = true
			}
		}
		if wrongMapping {
			continue
		}
		matched := true
		for _, song := range group {
			if e := ctx.Err(); e != nil {
				return plan, e
			}
			ok, e := original(ctx, artistString(song["id"]), asset)
			if e != nil {
				return plan, e
			}
			if !ok {
				matched = false
				break
			}
		}
		if matched {
			for _, song := range group {
				verified[artistString(song["id"])] = asset
			}
			plan.Counts["verified_aliases"] += len(group)
		} else {
			for _, song := range group {
				blocked[artistString(song["id"])] = true
			}
			plan.Counts["content_mismatches"] += len(group)
		}
	}
	resolved := map[string][]map[string]any{}
	assetOrder := []string{}
	for _, song := range songs {
		id := artistString(song["id"])
		if blocked[id] {
			plan.Counts["ambiguous"]++
			continue
		}
		var asset legacyNavAsset
		if m, ok := mappings[id]; ok {
			var found bool
			asset, found = byID[m.Asset]
			if !found {
				plan.Counts["unmatched"]++
				continue
			}
		} else {
			key := legacyNavSourcePath(legacyNavSongPath(song), root)
			if a, ok := verified[id]; ok {
				asset = a
			} else if key == "" || len(paths[key]) != 1 {
				plan.Counts["ambiguous"]++
				continue
			} else {
				c := byPath[key]
				if len(c) != 1 {
					if len(c) > 1 {
						plan.Counts["ambiguous"]++
					} else {
						plan.Counts["unmatched"]++
					}
					continue
				}
				asset = c[0]
			}
		}
		if _, ok := resolved[asset.ID]; !ok {
			assetOrder = append(assetOrder, asset.ID)
		}
		resolved[asset.ID] = append(resolved[asset.ID], song)
	}
	for _, asset := range assetOrder {
		group := resolved[asset]
		values := legacyNavValues(group[0])
		conflict := false
		for _, song := range group {
			if !mixRecipeJSONEqual(values, legacyNavValues(song)) {
				conflict = true
			}
		}
		if conflict {
			plan.Counts["state_conflicts"] += len(group)
			plan.Counts["ambiguous"] += len(group)
			continue
		}
		change := legacyNavChange{Asset: asset, Songs: group, Values: values, New: []legacyNavMapping{}}
		for _, song := range group {
			id := artistString(song["id"])
			if _, ok := mappings[id]; !ok {
				method := "unique_relative_path"
				if _, ok := verified[id]; ok {
					method = "verified_original_alias"
				}
				change.New = append(change.New, legacyNavMapping{id, asset, method})
				plan.Counts["mapped"]++
			}
		}
		plan.Counts["states_updated"] += len(group)
		plan.Changes = append(plan.Changes, change)
	}
	return plan, nil
}

func legacyNavReadSnapshot(ctx context.Context, tx pgx.Tx, library string, locked bool) (legacyNavSnapshot, error) {
	out := legacyNavSnapshot{Assets: []legacyNavAsset{}, Mappings: []legacyNavMapping{}}
	query := `SELECT id FROM libraries WHERE id=$1`
	if locked {
		query += ` FOR UPDATE`
	}
	var id string
	if e := tx.QueryRow(ctx, query, library).Scan(&id); e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			return out, &coreHTTPError{404, "라이브러리를 찾을 수 없습니다."}
		}
		return out, e
	}
	query = `SELECT id,relative_path,status,size,coalesce(content_hash,'') FROM file_assets WHERE library_id=$1 ORDER BY id`
	if locked {
		query += ` FOR SHARE`
	}
	rows, e := tx.Query(ctx, query, library)
	if e != nil {
		return out, e
	}
	bytes := 0
	for rows.Next() {
		var a legacyNavAsset
		if e = rows.Scan(&a.ID, &a.Path, &a.Status, &a.Size, &a.Hash); e != nil {
			break
		}
		bytes += len(a.ID) + len(a.Path) + len(a.Status) + len(a.Size) + len(a.Hash) + 128
		if len(out.Assets) >= 1000000 || bytes > 64<<20 {
			e = sourcePlaylistInvalid("동기화 파일 스냅샷 한도를 초과했습니다.")
			break
		}
		out.Assets = append(out.Assets, a)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return out, e
	}
	query = `SELECT external_id,asset_id,method FROM provider_mappings WHERE instance=$1 ORDER BY external_id`
	if locked {
		query += ` FOR SHARE`
	}
	rows, e = tx.Query(ctx, query, discoveryInstance)
	if e != nil {
		return out, e
	}
	for rows.Next() {
		var m legacyNavMapping
		if e = rows.Scan(&m.External, &m.Asset, &m.Method); e != nil {
			break
		}
		bytes += len(m.External) + len(m.Asset) + len(m.Method) + 96
		if len(out.Mappings) >= 1000000 || bytes > 64<<20 {
			e = sourcePlaylistInvalid("동기화 연결 스냅샷 한도를 초과했습니다.")
			break
		}
		out.Mappings = append(out.Mappings, m)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	return out, e
}
func (s *server) legacyNavSync(ctx context.Context, auth, library string, verify bool) (any, error) {
	read, e := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if e != nil {
		return nil, e
	}
	defer read.Rollback(ctx)
	_, e = s.authenticateAdmin(ctx, read, auth)
	var before legacyNavSnapshot
	if e == nil {
		before, e = legacyNavReadSnapshot(ctx, read, library, false)
	}
	if e != nil {
		return nil, e
	}
	if e = read.Commit(ctx); e != nil {
		return nil, e
	}
	c, e := s.legacyNavConfig()
	if e != nil {
		return nil, e
	}
	songs, e := s.legacyNavSongs(ctx, c)
	if e != nil {
		return nil, e
	}
	plan, e := legacyNavDecide(ctx, before, songs, c.navidromeMusicRoot, verify, func(ctx context.Context, id string, a legacyNavAsset) (bool, error) {
		return s.legacyNavOriginal(ctx, c, id, a)
	})
	if e != nil {
		return nil, e
	}
	write, e := s.pool.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer write.Rollback(ctx)
	actor, e := s.authenticateAdmin(ctx, write, auth)
	if e != nil {
		return nil, e
	}
	// Serialize with newer state-import apply for this same legacy instance.
	if _, e = write.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "musiccore:state-import-apply:"+actor.User+":"+discoveryInstance); e != nil {
		return nil, e
	}
	current, e := legacyNavReadSnapshot(ctx, write, library, true)
	if e != nil {
		return nil, e
	}
	if !slices.Equal(before.Assets, current.Assets) || !slices.Equal(before.Mappings, current.Mappings) {
		return nil, &coreHTTPError{409, "음악 파일이나 연결 정보가 바뀌었습니다. 동기화를 다시 실행하세요."}
	}
	// Deterministic asset order also agrees with state-import provider-state locks.
	sort.Slice(plan.Changes, func(i, j int) bool { return plan.Changes[i].Asset < plan.Changes[j].Asset })
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	for _, change := range plan.Changes {
		for _, m := range change.New {
			id, e := documentID()
			if e != nil {
				return nil, e
			}
			if _, e = write.Exec(ctx, `INSERT INTO provider_mappings(id,instance,external_id,asset_id,method) VALUES($1,$2,$3,$4,$5)`, id, discoveryInstance, m.External, m.Asset, m.Method); e != nil {
				return nil, documentWriteError(e)
			}
		}
		raw, e := json.Marshal(change.Values)
		if e != nil {
			return nil, e
		}
		if _, e = write.Exec(ctx, `INSERT INTO provider_user_state(instance,user_id,asset_id,"values",fetched_at) VALUES($1,$2,$3,$4::json,$5) ON CONFLICT(instance,user_id,asset_id) DO UPDATE SET "values"=excluded."values",fetched_at=excluded.fetched_at`, discoveryInstance, actor.User, change.Asset, string(raw), stamp); e != nil {
			return nil, documentWriteError(e)
		}
	}
	if e = write.Commit(ctx); e != nil {
		return nil, documentWriteError(e)
	}
	return plan.Counts, nil
}
