package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

func playbackSourceLimit() error {
	return &coreHTTPError{422, "이 범위는 큐 한도 20,000곡을 넘습니다. 더 작은 범위를 선택하세요."}
}

// QueueSource.catalog_query is an arbitrary dict until resolution. Its public
// catalog defaults still validate, but page fields cannot restrict a queue.
func playbackSourceQuery(values map[string]any) (tracksQuery, error) {
	allowed := map[string]bool{"query": true, "library_ids": true, "rule": true, "sort_by": true,
		"descending": true, "release_id": true, "artist_id": true, "artist_name": true, "artist_role": true}
	copy := make(map[string]any, len(values)+1)
	for key, value := range values {
		if !allowed[key] {
			return tracksQuery{}, &coreHTTPError{422, "재생 목록 범위에 페이지·표시 개수는 지정하지 마세요."}
		}
		copy[key] = value
	}
	copy["include_unavailable"] = false
	raw, err := json.Marshal(copy)
	if err != nil {
		return tracksQuery{}, err
	}
	q, err := parseTracksQuery(raw)
	if err != nil {
		return q, &coreHTTPError{422, "검색·필터 재생 범위가 올바르지 않습니다."}
	}
	return q, nil
}

func playbackSourceRelease(ctx context.Context, tx pgx.Tx, id string) (string, error) {
	seen := map[string]bool{}
	for {
		if seen[id] {
			return "", errTracksReleaseCycle
		}
		seen[id] = true
		var target string
		err := tx.QueryRow(ctx, `SELECT target_id FROM release_redirects WHERE source_id=$1`, id).Scan(&target)
		if errors.Is(err, pgx.ErrNoRows) {
			return id, nil
		}
		if err != nil {
			return "", err
		}
		id = target
	}
}

// Reuse the catalog SQL plan without hydrating browser metadata. allItems
// ignores the CatalogQuery default limit=100, retaining the complete count.
func playbackSourceIDs(ctx context.Context, tx pgx.Tx, actor principal, q tracksQuery, allItems bool, maximum int64, now time.Time) (int64, []string, error) {
	scope := actor.Libraries
	if len(q.LibraryIDs) > 0 {
		grants := map[string]bool{}
		for _, id := range scope {
			grants[id] = true
		}
		for _, id := range q.LibraryIDs {
			if !grants[id] {
				return 0, nil, &coreHTTPError{403, "이 라이브러리에 접근할 권한이 없습니다."}
			}
		}
		scope = q.LibraryIDs
	}
	if q.ReleaseID != "" {
		var err error
		q.ReleaseID, err = playbackSourceRelease(ctx, tx, q.ReleaseID)
		if err != nil {
			return 0, nil, err
		}
	}
	p, err := newTracksPlan(actor, scope, q, now.UTC())
	if err != nil {
		return 0, nil, err
	}
	var total int64
	if err = tx.QueryRow(ctx, p.statement("count(*)", ""), p.args...).Scan(&total); err != nil {
		return 0, nil, err
	}
	ids := []string{}
	if total == 0 {
		return total, ids, nil
	}
	order := ""
	if q.SortBy == "title" || q.SortBy == "artist" || q.SortBy == "album" {
		p.join("index")
		order = "ci." + q.SortBy
	} else {
		order = p.value(q.SortBy)
	}
	direction := " ASC NULLS LAST"
	if q.Descending {
		direction = " DESC NULLS FIRST"
	}
	limit, offset := q.Limit, q.Offset
	if allItems {
		limit, offset = maximum, 0
	}
	suffix := " ORDER BY " + order + direction + ", f.id" + direction + " LIMIT " + p.bind(limit) + " OFFSET " + p.bind(offset)
	rows, err := tx.Query(ctx, p.statement("f.id", suffix), p.args...)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return 0, nil, err
		}
		ids = append(ids, id)
	}
	return total, ids, rows.Err()
}

func playbackPlaylistIDs(ctx context.Context, tx pgx.Tx, actor principal, item *storedPlaylist, now time.Time) ([]string, error) {
	if item.Kind == "SMART" {
		raw, err := json.Marshal(map[string]any{"rule": item.Rule, "sort_by": item.SortBy, "limit": item.Limit,
			"include_unavailable": false, "descending": item.SortBy == "total_play_count"})
		if err != nil {
			return nil, err
		}
		q, err := parseTracksQuery(raw)
		if err != nil {
			return nil, err
		}
		_, ids, err := playbackSourceIDs(ctx, tx, actor, q, false, 0, now)
		return ids, err
	}
	if len(item.Entries) == 0 {
		return []string{}, nil
	}
	if err := playlistReferences(ctx, tx, actor, item.Entries); err != nil {
		return nil, err
	}
	q := tracksQuery{SortBy: "title", Limit: 5000, IncludeUnavailable: true, AssetIDs: item.Entries}
	_, selected, err := playbackSourceIDs(ctx, tx, actor, q, false, 0, now)
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	for _, id := range selected {
		found[id] = true
	}
	ids := []string{}
	for _, id := range item.Entries {
		if found[id] {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// Python int(value), clamped at zero, including its bool and fractional-number
// behavior. The unbounded integer preserves very large tag ordering.
func playbackCollectionNumber(value any, fallback int64) *big.Int {
	if text, ok := value.(string); ok {
		// Python int accepts all Unicode decimal digits, including Arabic and
		// fullwidth metadata. Convert Nd digits before the shared int parser.
		value = strings.Map(func(r rune) rune {
			for _, span := range unicode.Digit.R16 {
				if uint32(r) >= uint32(span.Lo) && uint32(r) <= uint32(span.Hi) && (uint32(r)-uint32(span.Lo))%uint32(span.Stride) == 0 {
					return '0' + rune((uint32(r)-uint32(span.Lo))/uint32(span.Stride)%10)
				}
			}
			for _, span := range unicode.Digit.R32 {
				if uint32(r) >= span.Lo && uint32(r) <= span.Hi && (uint32(r)-span.Lo)%span.Stride == 0 {
					return '0' + rune((uint32(r)-span.Lo)/span.Stride%10)
				}
			}
			return r
		}, documentStrip(text))
	}
	n, err := tracksInteger(value, false)
	if err != nil {
		return big.NewInt(fallback)
	}
	if n.Sign() < 0 {
		return new(big.Int)
	}
	return n
}

func playbackCollectionTitle(value any) (string, error) {
	if !tracksTruth(value) {
		return "", nil
	}
	if text, ok := value.(string); ok {
		return normalized(text), nil
	}
	if flag, ok := value.(bool); ok {
		if flag {
			return "true", nil
		}
		return "false", nil
	}
	if _, ok := value.(json.Number); ok {
		text, err := pythonCompactJSON(value)
		return normalized(text), err
	}
	// Non-scalar old tags require Python's container repr. Delegate rather than
	// changing an album collection's order/revision with Go formatting.
	return "", errPlaybackSessionUnsupported
}

func playbackResolveCollection(ctx context.Context, tx pgx.Tx, actor principal, kind, id string, now time.Time) ([]string, any, string, error) {
	collection, err := resolveCoreCollection(ctx, tx, actor, kind, id, now)
	if err != nil {
		return nil, nil, "", err
	}
	ids := make([]string, len(collection.Items))
	for i, item := range collection.Items {
		ids[i] = item.ID
	}
	return ids, collection.Name, collection.Revision, nil
}

func playbackCollectionDisc(value any) *big.Int {
	disc := playbackCollectionNumber(value, 1)
	if disc.Sign() == 0 {
		return big.NewInt(1)
	}
	return disc
}

// Browser pages and playback commands must share occurrence order, availability
// and revision, so that a cached browser index never starts a different track.
func resolveCoreCollection(ctx context.Context, tx pgx.Tx, actor principal, kind, id string, now time.Time) (coreCollection, error) {
	collection := coreCollection{Kind: kind, ID: id, Items: []tracksItem{}}
	var ids []string
	var version any
	var name any
	if kind == "playlist" {
		item, err := ownedPlaylist(ctx, tx, actor.User, id)
		if err != nil {
			return collection, err
		}
		ids, err = playbackPlaylistIDs(ctx, tx, actor, item, now)
		if err != nil {
			return collection, err
		}
		name, version = item.Name, item.Version
	} else {
		q := tracksQuery{ReleaseID: id, SortBy: "title", Limit: 5000, IncludeUnavailable: true}
		total, selected, err := playbackSourceIDs(ctx, tx, actor, q, false, 0, now)
		if err != nil {
			return collection, err
		}
		if total > 5000 {
			return collection, &coreHTTPError{422, "앨범은 최대 5,000곡까지 지원합니다."}
		}
		ids = selected
	}
	items, err := hydrateTracks(ctx, tx, actor.User, ids)
	if err != nil {
		return collection, err
	}
	if kind == "album" {
		if len(items) == 0 {
			return collection, &coreHTTPError{404, "앨범을 찾을 수 없습니다."}
		}
		type key struct {
			disc, track *big.Int
			title       string
		}
		keys := map[string]key{}
		for _, item := range items {
			title, err := playbackCollectionTitle(item.Metadata["title"])
			if err != nil {
				return collection, err
			}
			keys[item.ID] = key{playbackCollectionDisc(item.Metadata["disc_number"]), playbackCollectionNumber(item.Metadata["track_number"], 0), title}
		}
		sort.SliceStable(items, func(i, j int) bool {
			a, b := keys[items[i].ID], keys[items[j].ID]
			if cmp := a.disc.Cmp(b.disc); cmp != 0 {
				return cmp < 0
			}
			if cmp := a.track.Cmp(b.track); cmp != 0 {
				return cmp < 0
			}
			if a.title != b.title {
				return a.title < b.title
			}
			return items[i].ID < items[j].ID
		})
		name = items[0].Metadata["album"]
		if !tracksTruth(name) {
			name = "알 수 없는 앨범"
		}
	}
	entries := []any{}
	for _, item := range items {
		entries = append(entries, []any{item.ID, item.Available})
		if item.Available {
			collection.Items = append(collection.Items, item)
		}
	}
	raw, err := pythonCompactJSON(map[string]any{"kind": kind, "id": id, "version": version, "entries": entries})
	if err != nil {
		return collection, err
	}
	digest := sha256.Sum256([]byte(raw))
	collection.Name, collection.Version, collection.Revision = name, version, hex.EncodeToString(digest[:])
	collection.Total = len(collection.Items)
	collection.Unavailable = len(items) - collection.Total
	return collection, nil
}

// This is called inside the authorized command transaction. It reads catalog
// rows only; availability checks for explicit selection happen in storage.
func resolvePlaybackQueueSource(ctx context.Context, tx pgx.Tx, actor principal, administrator bool, source map[string]any, now time.Time) ([]string, map[string]any, error) {
	stamp := playbackStamp(now)
	if values, ok := source["asset_ids"].([]any); ok {
		ids := make([]string, len(values))
		for i, value := range values {
			var valid bool
			ids[i], valid = value.(string)
			if !valid {
				return nil, nil, errPlaybackSessionUnsupported
			}
		}
		return ids, map[string]any{"kind": "selection", "evaluated_at": stamp}, nil
	}
	var catalogQuery *tracksQuery
	if values, ok := source["catalog_query"].(map[string]any); ok {
		q, err := playbackSourceQuery(values)
		if err != nil {
			return nil, nil, err
		}
		catalogQuery = &q
	}
	if administrator {
		// Python allowed_ids reads the current library set at resolution time.
		rows, err := tx.Query(ctx, `SELECT id FROM libraries`)
		if err != nil {
			return nil, nil, err
		}
		actor.Libraries = []string{}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				break
			}
			actor.Libraries = append(actor.Libraries, id)
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			return nil, nil, err
		}
	}
	if catalogQuery != nil {
		values := source["catalog_query"].(map[string]any)
		total, ids, err := playbackSourceIDs(ctx, tx, actor, *catalogQuery, true, playbackMaxQueue+1, now)
		if err != nil {
			return nil, nil, err
		}
		if total > playbackMaxQueue {
			return nil, nil, playbackSourceLimit()
		}
		return ids, map[string]any{"kind": "catalog_query", "query": playbackClone(values), "evaluated_at": stamp}, nil
	}
	if scope, ok := source["catalog"].(map[string]any); ok {
		kind, _ := scope["kind"].(string)
		filters, args := []string{"f.status='available'", "f.catalog_duplicate=false", "l.status NOT IN ('unavailable','not_scanned')", "f.library_id=ANY($1::varchar[])"}, []any{actor.Libraries}
		join := ""
		if kind == "album" {
			id, _ := scope["album_id"].(string)
			id, err := playbackSourceRelease(ctx, tx, id)
			if err != nil {
				return nil, nil, err
			}
			join = " JOIN release_tracks rt ON rt.id=f.release_track_id"
			args = append(args, id)
			filters = append(filters, "rt.release_id=$2")
		} else if kind == "artist" {
			name, _ := scope["artist"].(string)
			artistID, _ := scope["artist_id"].(string)
			filter := "ta.name_key=$2"
			args = append(args, normalized(documentStrip(name)))
			if artistID != "" {
				args[1] = artistID
				filter = "ta.artist_id=coalesce((SELECT target_id FROM artist_redirects WHERE source_id=$2),$2::varchar)"
			}
			filters = append(filters, "f.id IN (SELECT ta.asset_id FROM track_artists ta WHERE ta.role IN ('primary','featured','album','composer','lyricist','remixer','conductor') AND "+filter+")")
		}
		query := "SELECT f.id FROM file_assets f JOIN libraries l ON l.id=f.library_id" + join + " WHERE "
		for i, filter := range filters {
			if i > 0 {
				query += " AND "
			}
			query += filter
		}
		rows, err := tx.Query(ctx, query+" ORDER BY f.id LIMIT 20001", args...)
		if err != nil {
			return nil, nil, err
		}
		ids := []string{}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				break
			}
			ids = append(ids, id)
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			return nil, nil, err
		}
		if len(ids) > playbackMaxQueue {
			return nil, nil, playbackSourceLimit()
		}
		return ids, map[string]any{"kind": kind, "album_id": scope["album_id"], "artist": scope["artist"], "evaluated_at": stamp}, nil
	}
	if ref, ok := source["collection"].(map[string]any); ok {
		kind, _ := ref["kind"].(string)
		id, _ := ref["id"].(string)
		ids, name, revision, err := playbackResolveCollection(ctx, tx, actor, kind, id, now)
		if err != nil {
			return nil, nil, err
		}
		if revision != ref["expected_revision"] {
			return nil, nil, &coreHTTPError{409, "목록이 변경됐습니다. 다시 여세요."}
		}
		return ids, map[string]any{"kind": kind, "collection_id": id, "collection_name": name, "collection_revision": revision, "evaluated_at": stamp}, nil
	}
	id, _ := source["playlist_id"].(string)
	item, err := ownedPlaylist(ctx, tx, actor.User, id)
	if err != nil {
		return nil, nil, err
	}
	if value := source["expected_playlist_version"]; value != nil {
		version, err := tracksInteger(value, true)
		if err != nil {
			return nil, nil, err
		}
		if version.Cmp(big.NewInt(item.Version)) != 0 {
			return nil, nil, &coreHTTPError{409, "재생목록이 변경됐습니다. 최신 목록을 불러오세요."}
		}
	}
	ids, err := playbackPlaylistIDs(ctx, tx, actor, item, now)
	if err != nil {
		return nil, nil, err
	}
	kind := "static"
	if item.Kind == "SMART" {
		kind = "smart"
	}
	return ids, map[string]any{"kind": kind, "playlist_id": item.ID, "playlist_name": item.Name, "playlist_version": item.Version, "evaluated_at": stamp}, nil
}
