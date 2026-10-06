package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func (s *server) subsonicAlbumPage(ctx context.Context, tx pgx.Tx, actor principal, endpoint string, p url.Values) (map[string]any, http.Header, error) {
	kind := subsonicParam(p, "type")
	if kind == "" {
		kind = "newest"
	}
	order, ok := map[string]string{"newest": "added", "alphabeticalByArtist": "artist", "alphabeticalByName": "title", "random": "random", "byGenre": "title", "starred": "title", "highest": "title", "frequent": "title", "recent": "title", "byYear": "title"}[kind]
	if !ok {
		return nil, nil, &subsonicError{0, "Album list type is not supported: " + kind}
	}
	offset, e := subsonicNumber(p, "offset", 0, 10000000)
	if e != nil {
		return nil, nil, e
	}
	size, e := subsonicNumber(p, "size", 10, 500)
	if e != nil {
		return nil, nil, e
	}
	ranked := kind == "highest" || kind == "frequent" || kind == "recent" || kind == "byYear"
	q := albumQuery{Sort: order, Offset: offset, Limit: max(1, size), Seed: playbackStamp(time.Now()), Genre: subsonicParam(p, "genre")}
	if kind == "starred" {
		favorite := true
		q.Favorite = &favorite
	}
	if ranked {
		q.Offset = 0
		q.Limit = 1000000
	}
	albums, total, e := subsonicAlbums(ctx, tx, actor, q)
	if e != nil {
		return nil, nil, e
	}
	if size == 0 && !ranked {
		albums = nil
	}
	if kind == "byYear" {
		start, e := subsonicNumber(p, "fromYear", 0, 9999)
		if e != nil {
			return nil, nil, e
		}
		end, e := subsonicNumber(p, "toYear", 9999, 9999)
		if e != nil {
			return nil, nil, e
		}
		filtered := []map[string]any{}
		for _, album := range albums {
			if album["year"] != nil {
				year := subsonicInt(album["year"])
				if year >= int64(min(start, end)) && year <= int64(max(start, end)) {
					filtered = append(filtered, album)
				}
			}
		}
		sort.SliceStable(filtered, func(i, j int) bool {
			a, b := subsonicInt(filtered[i]["year"]), subsonicInt(filtered[j]["year"])
			less := a < b
			if a == b {
				less = subsonicValue(filtered[i]["id"]) < subsonicValue(filtered[j]["id"])
			}
			if start > end {
				return !less
			}
			return less
		})
		total = int64(len(filtered))
		begin := min(offset, len(filtered))
		albums = filtered[begin:min(begin+size, len(filtered))]
	} else if ranked {
		plan, e := newTracksPlan(actor, actor.Libraries, tracksQuery{}, time.Now())
		if e != nil {
			return nil, nil, e
		}
		field := map[string]string{"highest": "rating", "frequent": "total_play_count", "recent": "total_last_played"}[kind]
		column := plan.value(field)
		rank := map[string]string{"highest": "avg", "frequent": "sum", "recent": "max"}[kind] + "(" + column + ")"
		condition := rank + ">0"
		if kind == "recent" {
			condition = rank + " IS NOT NULL"
		}
		grouped := plan.statement("rt.release_id,"+rank+" AS rank", " GROUP BY rt.release_id HAVING "+condition)
		if e = tx.QueryRow(ctx, "SELECT count(*) FROM ("+grouped+") ranks", plan.args...).Scan(&total); e != nil {
			return nil, nil, e
		}
		limit, skip := plan.bind(size), plan.bind(offset)
		result, e := tx.Query(ctx, plan.statement("rt.release_id,"+rank+" AS rank", " GROUP BY rt.release_id HAVING "+condition+" ORDER BY rank DESC,rt.release_id LIMIT "+limit+" OFFSET "+skip), plan.args...)
		if e != nil {
			return nil, nil, e
		}
		ids := []string{}
		for result.Next() {
			var id string
			var rank any
			if e = result.Scan(&id, &rank); e != nil {
				result.Close()
				return nil, nil, e
			}
			ids = append(ids, id)
		}
		e = result.Err()
		result.Close()
		if e != nil {
			return nil, nil, e
		}
		lookup := map[string]map[string]any{}
		for _, album := range albums {
			lookup[subsonicValue(album["id"])] = album
		}
		albums = nil
		for _, id := range ids {
			if album, ok := lookup[id]; ok {
				albums = append(albums, album)
			}
		}
	}
	key := "albumList"
	if strings.HasSuffix(endpoint, "2") {
		key += "2"
	}
	return map[string]any{key: map[string]any{"album": subsonicAlbumList(albums)}}, http.Header{"X-Total-Count": []string{fmt.Sprint(total)}}, nil
}

func subsonicWriteState(ctx context.Context, tx pgx.Tx, actor principal, endpoint string, p url.Values) error {
	if len(p["id"])+len(p["albumId"])+len(p["artistId"]) > 5000 {
		return subsonicInvalid("Too many IDs")
	}
	recordings := map[string]bool{}
	for _, selection := range []struct {
		key   string
		limit int64
	}{{"id", 1}, {"albumId", 5000}, {"artistId", 5000}} {
		for _, id := range p[selection.key] {
			q := tracksQuery{Limit: selection.limit}
			switch selection.key {
			case "id":
				q.AssetIDs = []string{id}
			case "albumId":
				q.ReleaseID = id
			case "artistId":
				q.ArtistID = id
			}
			rows, e := subsonicSongs(ctx, tx, actor, q)
			if e != nil {
				return e
			}
			for _, row := range rows {
				recordings[row.RecordingID] = true
			}
		}
	}
	patch := map[string]any{"favorite": endpoint == "star"}
	if endpoint == "setRating" {
		rating, e := subsonicNumber(p, "rating", 0, 5)
		if e != nil {
			return e
		}
		patch = map[string]any{"rating": rating}
	}
	raw, e := json.Marshal(patch)
	if e != nil {
		return e
	}
	ids := []string{}
	for id := range recordings {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		_, e = tx.Exec(ctx, `INSERT INTO core_user_state(user_id,recording_id,"values",version) VALUES($1,$2,$3,1) ON CONFLICT(user_id,recording_id) DO UPDATE SET "values"=(core_user_state."values"::jsonb||excluded."values"::jsonb)::json,version=core_user_state.version+1`, actor.User, id, raw)
		if e != nil {
			return e
		}
	}
	return nil
}
func subsonicUUID5(value string) string {
	namespace, _ := hex.DecodeString("6ba7b8119dad11d180b400c04fd430c8")
	hash := sha1.New()
	_, _ = hash.Write(namespace)
	_, _ = hash.Write([]byte(value))
	b := hash.Sum(nil)[:16]
	b[6] = (b[6] & 15) | 0x50
	b[8] = (b[8] & 63) | 0x80
	text := hex.EncodeToString(b)
	return text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:]
}
func subsonicPythonStamp(stamp time.Time) string {
	stamp = stamp.UTC()
	result := stamp.Format("2006-01-02T15:04:05")
	if micro := stamp.Nanosecond() / 1000; micro != 0 {
		result += fmt.Sprintf(".%06d", micro)
	}
	return result + "+00:00"
}
func subsonicScrobble(ctx context.Context, tx pgx.Tx, actor principal, p url.Values) error {
	if subsonicParam(p, "submission") == "false" {
		return nil
	}
	ids, times := p["id"], p["time"]
	if len(ids) > 5000 || len(times) > 0 && len(times) != len(ids) {
		return subsonicInvalid("Invalid scrobble batch")
	}
	client := subsonicParam(p, "c")
	clientIdentity := client
	if !p.Has("c") {
		client = "unknown"
		clientIdentity = "None"
	}
	for i, id := range ids {
		recording, e := accessibleRecording(ctx, tx, actor, id)
		if e != nil {
			return e
		}
		stamp := time.Now().UTC()
		if len(times) > 0 {
			n, e := playlistInteger(times[i])
			if e != nil || !n.IsInt64() {
				return subsonicInvalid("Invalid scrobble time")
			}
			seconds := float64(n.Int64()) / 1000
			whole, fraction := math.Modf(seconds)
			stamp = time.Unix(int64(whole), int64(math.RoundToEven(fraction*1e6))*1000).UTC()
		}
		if stamp.Year() < 1 || stamp.Year() > 9999 {
			return subsonicInvalid("Invalid scrobble time")
		}
		if stamp.After(time.Now()) {
			return subsonicInvalid("Future scrobble time")
		}
		text := subsonicPythonStamp(stamp)
		event := subsonicUUID5("musiccore:subsonic:" + actor.User + ":" + clientIdentity + ":" + id + ":" + text)
		var duration *float64
		e = tx.QueryRow(ctx, `SELECT (tags->>'duration')::double precision FROM file_assets WHERE id=$1`, id).Scan(&duration)
		if e != nil {
			return e
		}
		seconds := float64(1)
		if duration != nil && *duration > 1 && !math.IsInf(*duration, 0) && !math.IsNaN(*duration) {
			seconds = *duration
		}
		_, e = tx.Exec(ctx, `INSERT INTO listen_events(event_id,user_id,recording_id,source,session_id,played_at,listened_seconds) VALUES($1,$2,$3,'opensubsonic',$4,$5,$6) ON CONFLICT(event_id) DO NOTHING`, event, actor.User, recording, m3uTruncate(client, 100), text, seconds)
		if e != nil {
			return e
		}
	}
	return nil
}

func subsonicQueue(ctx context.Context, tx pgx.Tx, actor principal, endpoint string, p url.Values) (map[string]any, http.Header, error) {
	if endpoint == "savePlayQueue" {
		ids := p["id"]
		if ids == nil {
			ids = []string{}
		}
		current := subsonicParam(p, "current")
		found := len(ids) == 0
		for _, id := range ids {
			if current == id {
				found = true
			}
		}
		if len(ids) > 5000 || !found {
			return nil, nil, subsonicInvalid("Invalid play queue")
		}
		if e := playlistReferences(ctx, tx, actor, ids); e != nil {
			return nil, nil, e
		}
		position, e := subsonicNumber(p, "position", 0, 86400000)
		if e != nil {
			return nil, nil, e
		}
		var selected any
		if len(ids) > 0 {
			selected = current
		} else {
			position = 0
		}
		client := subsonicParam(p, "c")
		if !p.Has("c") {
			client = "unknown"
		}
		raw, _ := json.Marshal(ids)
		_, e = tx.Exec(ctx, `INSERT INTO subsonic_queues(user_id,entries,current,"position",client,updated_at) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(user_id) DO UPDATE SET entries=excluded.entries,current=excluded.current,"position"=excluded."position",client=excluded.client,updated_at=excluded.updated_at`, actor.User, raw, selected, position, m3uTruncate(client, 100), playbackStamp(time.Now()))
		return map[string]any{}, nil, e
	}
	var raw json.RawMessage
	var current *string
	var position int
	var client, stamp string
	e := tx.QueryRow(ctx, `SELECT entries,current,"position",client,updated_at FROM subsonic_queues WHERE user_id=$1`, actor.User).Scan(&raw, &current, &position, &client, &stamp)
	if errors.Is(e, pgx.ErrNoRows) {
		return map[string]any{"playQueue": map[string]any{"username": actor.User, "entry": []any{}}}, nil, nil
	}
	if e != nil {
		return nil, nil, e
	}
	var ids []string
	if e = tracksDecode(raw, &ids); e != nil {
		return nil, nil, e
	}
	lookup := map[string]map[string]any{}
	if len(ids) > 0 {
		rows, e := subsonicSongs(ctx, tx, actor, tracksQuery{AssetIDs: ids, Limit: 5000})
		if e != nil {
			return nil, nil, e
		}
		for _, row := range rows {
			lookup[row.ID] = subsonicSong(row)
		}
	}
	entries := []any{}
	for _, id := range ids {
		if song, ok := lookup[id]; ok {
			entries = append(entries, song)
		}
	}
	var selected any
	if current != nil {
		if _, ok := lookup[*current]; ok {
			selected = *current
		}
	}
	if selected == nil {
		position = 0
	}
	return map[string]any{"playQueue": map[string]any{"username": actor.User, "changed": stamp, "changedBy": client, "current": selected, "position": position, "entry": entries}}, nil, nil
}

func subsonicPlaylists(ctx context.Context, tx pgx.Tx, actor principal, endpoint string, p url.Values) (map[string]any, http.Header, error) {
	if endpoint == "getPlaylists" {
		rows, e := tx.Query(ctx, `SELECT `+playlistColumns+` FROM playlists WHERE owner_id=$1`, actor.User)
		if e != nil {
			return nil, nil, e
		}
		items := []*storedPlaylist{}
		for rows.Next() {
			item, e := scanPlaylist(rows)
			if e != nil {
				rows.Close()
				return nil, nil, e
			}
			items = append(items, item)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, nil, e
		}
		lists := []any{}
		for _, item := range items {
			value, e := subsonicPlaylist(ctx, tx, actor, item, false)
			if e != nil {
				return nil, nil, e
			}
			lists = append(lists, value)
		}
		return map[string]any{"playlists": map[string]any{"playlist": lists}}, nil, nil
	}
	id := subsonicParam(p, "playlistId")
	if endpoint == "deletePlaylist" || endpoint == "getPlaylist" {
		id = subsonicParam(p, "id")
	}
	var item *storedPlaylist
	var e error
	if id != "" {
		suffix := ""
		if endpoint != "getPlaylist" {
			suffix = " FOR UPDATE"
		}
		item, e = scanPlaylist(tx.QueryRow(ctx, `SELECT `+playlistColumns+` FROM playlists WHERE id=$1`+suffix, id))
		if e != nil {
			return nil, nil, e
		}
		if item == nil || item.User != actor.User {
			return nil, nil, &subsonicError{70, "Playlist not found"}
		}
	}
	if endpoint == "getPlaylist" {
		if item == nil {
			return nil, nil, &subsonicError{70, "Playlist not found"}
		}
		value, e := subsonicPlaylist(ctx, tx, actor, item, true)
		return map[string]any{"playlist": value}, nil, e
	}
	if item != nil && item.Kind != "STATIC" {
		return nil, nil, &subsonicError{50, "Smart playlist is managed by Core"}
	}
	if endpoint == "deletePlaylist" {
		if item == nil {
			return nil, nil, subsonicInvalid("Missing playlist ID")
		}
		_, e = tx.Exec(ctx, `DELETE FROM playlists WHERE id=$1 AND owner_id=$2`, id, actor.User)
		return map[string]any{}, nil, e
	}
	creating := item == nil
	if creating {
		if endpoint != "createPlaylist" || documentStrip(subsonicParam(p, "name")) == "" {
			return nil, nil, subsonicInvalid("Missing playlist name or ID")
		}
		id, e = documentID()
		if e != nil {
			return nil, nil, e
		}
		item = &storedPlaylist{playlistDocument: playlistDocument{ID: id, Name: m3uTruncate(documentStrip(subsonicParam(p, "name")), 200), Kind: "STATIC", Entries: []string{}, SortBy: "title", Limit: 5000, Version: 0}, User: actor.User}
	}
	entries := append([]string{}, item.Entries...)
	if endpoint == "createPlaylist" {
		entries = append([]string{}, p["songId"]...)
	} else {
		remove := map[int]bool{}
		for _, value := range p["songIndexToRemove"] {
			index, e := subsonicNumber(url.Values{"index": []string{value}}, "index", 0, max(0, len(entries)-1))
			if e != nil {
				return nil, nil, e
			}
			remove[index] = true
		}
		filtered := []string{}
		for i, id := range entries {
			if !remove[i] {
				filtered = append(filtered, id)
			}
		}
		entries = append(filtered, p["songIdToAdd"]...)
	}
	if len(entries) > 5000 {
		return nil, nil, subsonicInvalid("Playlist is too large")
	}
	if e = playlistReferences(ctx, tx, actor, entries); e != nil {
		return nil, nil, e
	}
	if p.Has("name") {
		name := documentStrip(subsonicParam(p, "name"))
		if name == "" {
			return nil, nil, subsonicInvalid("Empty playlist name")
		}
		item.Name = m3uTruncate(name, 200)
	}
	item.Entries = entries
	item.Version++
	encoded, _ := json.Marshal(entries)
	if creating {
		_, e = tx.Exec(ctx, `INSERT INTO playlists(id,owner_id,name,kind,rule,entries,sort_by,"limit",version) VALUES($1,$2,$3,'STATIC','null',$4,'title',5000,1)`, item.ID, actor.User, item.Name, encoded)
	} else {
		_, e = tx.Exec(ctx, `UPDATE playlists SET name=$3,entries=$4,version=version+1 WHERE id=$1 AND owner_id=$2`, item.ID, actor.User, item.Name, encoded)
	}
	if e != nil {
		return nil, nil, documentWriteError(e)
	}
	if endpoint == "createPlaylist" {
		value, e := subsonicPlaylist(ctx, tx, actor, item, true)
		return map[string]any{"playlist": value}, nil, e
	}
	return map[string]any{}, nil, nil
}
