package main

import (
	"context"
	"crypto/md5"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type subsonicError struct {
	Code    int
	Message string
}

func (e *subsonicError) Error() string     { return e.Message }
func subsonicInvalid(message string) error { return &subsonicError{10, message} }
func subsonicParam(p url.Values, key string) string {
	values := p[key]
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}
func subsonicNumber(p url.Values, key string, defaultValue, maxValue int) (int, error) {
	value := defaultValue
	if p.Has(key) {
		n, e := playlistInteger(subsonicParam(p, key))
		if e != nil || !n.IsInt64() || n.Sign() < 0 || n.Int64() > int64(maxValue) {
			return 0, subsonicInvalid("Invalid " + key)
		}
		value = int(n.Int64())
	}
	return value, nil
}
func subsonicValue(value any) string {
	if value == nil {
		return ""
	}
	switch v := value.(type) {
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case json.Number:
		return string(v)
	default:
		return fmt.Sprint(value)
	}
}
func subsonicInt(value any) int64 {
	switch v := value.(type) {
	case json.Number:
		f, _ := v.Float64()
		return int64(f)
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	}
	return 0
}
func subsonicStrings(value any) []string {
	result := []string{}
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			result = append(result, subsonicValue(item))
		}
	case []string:
		return v
	}
	return result
}
func subsonicEnvelope(w http.ResponseWriter, r *http.Request, data map[string]any, err error) {
	body := map[string]any{"status": "ok", "version": "1.16.1", "type": "MusicCore", "serverVersion": "0.1.0", "openSubsonic": true}
	for k, v := range data {
		body[k] = v
	}
	if err != nil {
		code, message := 0, "Server request failed"
		var protocol *subsonicError
		var core *coreHTTPError
		var media *mediaFailure
		switch {
		case errors.As(err, &protocol):
			code, message = protocol.Code, protocol.Message
		case errors.Is(err, errUnauthorized):
			code, message = 40, "Invalid credentials"
		case errors.As(err, &core):
			message = core.Message
			if core.Status == 403 {
				code = 50
			}
			if core.Status == 404 {
				code = 70
			}
		case errors.As(err, &media):
			message = media.message
			if media.status == 401 {
				code = 40
			}
			if media.status == 403 {
				code = 50
			}
			if media.status == 404 {
				code = 70
			}
		}
		body["status"] = "failed"
		body["error"] = map[string]any{"code": code, "message": message}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Music-Core-Standard-API", "go-postgresql")
	if subsonicParam(r.URL.Query(), "f") == "json" {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "HEAD" {
			_ = json.NewEncoder(w).Encode(map[string]any{"subsonic-response": body})
		}
		return
	}
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	if r.Method == "HEAD" {
		return
	}
	_, _ = io.WriteString(w, xml.Header)
	encoder := xml.NewEncoder(w)
	var fill func(string, any, bool) error
	fill = func(name string, value any, root bool) error {
		start := xml.StartElement{Name: xml.Name{Local: name}}
		if root {
			start.Attr = append(start.Attr, xml.Attr{Name: xml.Name{Local: "xmlns"}, Value: "http://subsonic.org/restapi"})
		}
		values, object := value.(map[string]any)
		keys := []string{}
		if object {
			for key := range values {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				v := values[key]
				if v == nil {
					continue
				}
				switch v.(type) {
				case map[string]any, []any:
				default:
					start.Attr = append(start.Attr, xml.Attr{Name: xml.Name{Local: key}, Value: subsonicValue(v)})
				}
			}
		}
		if e := encoder.EncodeToken(start); e != nil {
			return e
		}
		if object {
			for _, key := range keys {
				switch v := values[key].(type) {
				case map[string]any:
					if e := fill(key, v, false); e != nil {
						return e
					}
				case []any:
					for _, entry := range v {
						child := key
						if key == "versions" {
							child = "version"
						}
						if e := fill(child, entry, false); e != nil {
							return e
						}
					}
				}
			}
		} else {
			if e := encoder.EncodeToken(xml.CharData(subsonicValue(value))); e != nil {
				return e
			}
		}
		return encoder.EncodeToken(start.End())
	}
	_ = fill("subsonic-response", body, true)
	_ = encoder.Flush()
}

func (s *server) subsonicAuthenticate(ctx context.Context, tx pgx.Tx, p url.Values) (principal, string, error) {
	key, token := subsonicParam(p, "apiKey"), subsonicParam(p, "p")
	if key != "" && (p.Has("u") || p.Has("p") || p.Has("t") || p.Has("s")) || p.Has("p") && (p.Has("t") || p.Has("s")) {
		return principal{}, "", &subsonicError{43, "Multiple authentication mechanisms"}
	}
	if key != "" {
		token = key
	}
	if strings.HasPrefix(token, "enc:") {
		data, e := hex.DecodeString(token[4:])
		if e != nil || !utf8.Valid(data) {
			return principal{}, "", &subsonicError{40, "Invalid credentials"}
		}
		token = string(data)
	}
	if subsonicParam(p, "t") != "" {
		salt := subsonicParam(p, "s")
		if salt == "" || subsonicParam(p, "u") != "owner" || utf8.RuneCountInString(salt) > 1024 {
			return principal{}, "", &subsonicError{40, "Invalid credentials"}
		}
		hash := md5.Sum(append(append([]byte{}, s.mediaSecret...), []byte(salt)...))
		expected := hex.EncodeToString(hash[:])
		if subtle.ConstantTimeCompare([]byte(expected), []byte(subsonicParam(p, "t"))) != 1 {
			return principal{}, "", &subsonicError{40, "Invalid credentials"}
		}
		token = string(s.mediaSecret)
	}
	auth := "Bearer " + token
	actor, e := s.authenticate(ctx, tx, auth)
	if e != nil {
		if errors.Is(e, errUnauthorized) {
			code := 40
			if key != "" {
				code = 44
			}
			return actor, "", &subsonicError{code, "Invalid credentials"}
		}
		return actor, "", e
	}
	if key == "" && subsonicParam(p, "u") != actor.User {
		return actor, "", &subsonicError{40, "Invalid credentials"}
	}
	return actor, auth, nil
}

func subsonicSong(row tracksItem) map[string]any {
	m := row.Metadata
	names, artistIDs := subsonicStrings(m["artist"]), subsonicStrings(m["artist_ids"])
	artists := []any{}
	for i, id := range artistIDs {
		if i < len(names) {
			artists = append(artists, map[string]any{"id": id, "name": names[i]})
		}
	}
	title := m["title"]
	if !tracksTruth(title) {
		title = row.Path
	}
	album := m["album"]
	if !tracksTruth(album) {
		album = ""
	}
	codec := strings.ToLower(subsonicValue(m["codec"]))
	result := map[string]any{"id": row.ID, "parent": row.ReleaseID, "albumId": row.ReleaseID, "isDir": false, "title": title, "album": album, "artist": strings.Join(names, ", "), "artists": artists, "coverArt": row.ID, "duration": subsonicInt(m["duration"]), "suffix": codec, "contentType": "audio/" + codec, "bitRate": subsonicInt(m["bitrate"]), "playCount": m["total_play_count"], "userRating": m["rating"], "genre": strings.Join(subsonicStrings(m["genre"]), ", "), "path": row.Path, "type": "music"}
	if result["playCount"] == nil {
		result["playCount"] = int64(0)
	}
	if !tracksTruth(result["userRating"]) {
		result["userRating"] = int64(0)
	}
	if len(artistIDs) > 0 {
		result["artistId"] = artistIDs[0]
	}
	for from, to := range map[string]string{"year": "year", "track_number": "track", "disc_number": "discNumber", "sample_rate": "samplingRate", "bit_depth": "bitDepth"} {
		if v := m[from]; v != nil {
			result[to] = v
		}
	}
	if tracksTruth(m["favorite"]) {
		result["starred"] = playbackStamp(time.Now())
	}
	return result
}
func subsonicAlbum(row map[string]any) map[string]any {
	refs, ok := row["artist_refs"].([]any)
	if !ok {
		refs = []any{}
	}
	result := map[string]any{"id": row["id"], "name": row["title"], "title": row["title"], "artist": strings.Join(subsonicStrings(row["artists"]), ", "), "artists": refs, "coverArt": row["cover_id"], "songCount": row["count"], "duration": subsonicInt(row["duration"]), "created": row["added"], "year": row["year"]}
	if len(refs) > 0 {
		if ref, ok := refs[0].(map[string]any); ok {
			result["artistId"] = ref["id"]
		}
	}
	return result
}
func subsonicSongs(ctx context.Context, tx pgx.Tx, actor principal, q tracksQuery) ([]tracksItem, error) {
	if q.SortBy == "" {
		q.SortBy = "title"
	}
	if q.Limit == 0 {
		q.Limit = 5000
	}
	raw, e := queryTracks(ctx, tx, actor, q)
	if e != nil {
		return nil, e
	}
	var page struct{ Items []tracksItem }
	e = tracksDecode(raw, &page)
	return page.Items, e
}
func subsonicSongList(rows []tracksItem) []any {
	result := make([]any, len(rows))
	for i, row := range rows {
		result[i] = subsonicSong(row)
	}
	return result
}
func subsonicAlbums(ctx context.Context, tx pgx.Tx, actor principal, q albumQuery) ([]map[string]any, int64, error) {
	if q.Sort == "" {
		q.Sort = "title"
	}
	if q.Limit == 0 {
		q.Limit = 1000000
	}
	if _, e := prepareProjection(ctx, tx, actor.Libraries); e != nil {
		return nil, 0, e
	}
	raw, e := browse(ctx, tx, actor, q)
	if e != nil {
		return nil, 0, e
	}
	var page struct {
		Items []map[string]any
		Total int64
	}
	e = tracksDecode(raw, &page)
	return page.Items, page.Total, e
}
func subsonicAlbumList(rows []map[string]any) []any {
	result := make([]any, len(rows))
	for i, row := range rows {
		result[i] = subsonicAlbum(row)
	}
	return result
}
func subsonicArtistList(ctx context.Context, tx pgx.Tx, actor principal, q artistQuery) ([]any, error) {
	page, e := queryArtists(ctx, tx, actor, q)
	if e != nil {
		return nil, e
	}
	var rows []map[string]any
	if e = tracksDecode(page["items"].(json.RawMessage), &rows); e != nil {
		return nil, e
	}
	result := make([]any, len(rows))
	for i, row := range rows {
		result[i] = map[string]any{"id": row["id"], "name": row["name"], "albumCount": row["albums"]}
	}
	return result, nil
}
func subsonicPlaylist(ctx context.Context, tx pgx.Tx, actor principal, item *storedPlaylist, entries bool) (map[string]any, error) {
	var rows []tracksItem
	var e error
	if item.Kind == "SMART" {
		page, e := playlistItems(ctx, tx, actor, item)
		if e != nil {
			return nil, e
		}
		rows = page.(map[string]any)["items"].([]tracksItem)
	} else if len(item.Entries) > 0 {
		found, e := subsonicSongs(ctx, tx, actor, tracksQuery{AssetIDs: item.Entries, Limit: 5000})
		if e != nil {
			return nil, e
		}
		lookup := map[string]tracksItem{}
		for _, row := range found {
			lookup[row.ID] = row
		}
		for _, id := range item.Entries {
			if row, ok := lookup[id]; ok {
				rows = append(rows, row)
			}
		}
	}
	if e != nil {
		return nil, e
	}
	stamp := playbackStamp(time.Now())
	duration := float64(0)
	for _, row := range rows {
		if seconds, ok := playbackNumber(row.Metadata["duration"]); ok {
			duration += seconds
		}
	}
	var cover any
	if len(rows) > 0 {
		cover = rows[0].ID
	}
	result := map[string]any{"id": item.ID, "name": item.Name, "owner": item.User, "public": false, "songCount": len(rows), "duration": int64(duration), "created": stamp, "changed": stamp, "coverArt": cover}
	if entries {
		result["entry"] = subsonicSongList(rows)
	}
	return result, nil
}

func (s *server) runSubsonic(ctx context.Context, tx pgx.Tx, actor principal, endpoint string, p url.Values) (map[string]any, http.Header, error) {
	data := func(key string, value any) (map[string]any, http.Header, error) {
		return map[string]any{key: value}, nil, nil
	}
	fail := func(e error) (map[string]any, http.Header, error) { return nil, nil, e }
	if lib := subsonicParam(p, "musicFolderId"); lib != "" {
		if !hasLibrary(actor.Libraries, lib) {
			return fail(&subsonicError{50, "Library permission denied"})
		}
		actor.Libraries = []string{lib}
	}
	switch endpoint {
	case "ping":
		return map[string]any{}, nil, nil
	case "getLicense":
		return data("license", map[string]any{"valid": true})
	case "tokenInfo":
		return data("tokenInfo", map[string]any{"username": actor.User})
	case "getUser":
		hash, e := hex.DecodeString(actor.Digest)
		if e != nil {
			return fail(e)
		}
		admin := subtle.ConstantTimeCompare(hash, s.adminDigest[:]) == 1
		folders := make([]any, len(actor.Libraries))
		for i, id := range actor.Libraries {
			folders[i] = id
		}
		return data("user", map[string]any{"username": actor.User, "adminRole": admin, "streamRole": true, "downloadRole": true, "scrobblingEnabled": true, "folder": folders})
	case "getMusicFolders":
		rows, e := tx.Query(ctx, `SELECT id,name FROM libraries WHERE id=ANY($1::varchar[])`, actor.Libraries)
		if e != nil {
			return fail(e)
		}
		folders := []any{}
		for rows.Next() {
			var id, name string
			if e = rows.Scan(&id, &name); e != nil {
				rows.Close()
				return fail(e)
			}
			folders = append(folders, map[string]any{"id": id, "name": name})
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return fail(e)
		}
		return data("musicFolders", map[string]any{"musicFolder": folders})
	case "getArtists", "getIndexes":
		artists, e := subsonicArtistList(ctx, tx, actor, artistQuery{Limit: 1000000})
		if e != nil {
			return fail(e)
		}
		groups := map[string][]any{}
		order := []string{}
		for _, v := range artists {
			a := v.(map[string]any)
			name := subsonicValue(a["name"])
			index := "#"
			if name != "" {
				index = strings.ToUpper(string([]rune(name)[0]))
			}
			if _, ok := groups[index]; !ok {
				order = append(order, index)
			}
			groups[index] = append(groups[index], a)
		}
		indexes := []any{}
		for _, key := range order {
			indexes = append(indexes, map[string]any{"name": key, "artist": groups[key]})
		}
		key := "artists"
		if endpoint == "getIndexes" {
			key = "indexes"
		}
		return data(key, map[string]any{"index": indexes, "ignoredArticles": ""})
	case "getArtist", "getArtistInfo2", "getArtistInfo":
		id, e := artistTarget(ctx, tx, subsonicParam(p, "id"))
		if e != nil {
			return fail(e)
		}
		var name string
		var mbid *string
		var profile json.RawMessage
		e = tx.QueryRow(ctx, `SELECT a.name,a.musicbrainz_id,coalesce(p."values",'{}'::json) FROM artists a LEFT JOIN artist_profiles p ON p.artist_id=a.id WHERE a.id=$1`, id).Scan(&name, &mbid, &profile)
		if errors.Is(e, pgx.ErrNoRows) {
			return fail(&subsonicError{70, "Artist not found"})
		}
		if e != nil {
			return fail(e)
		}
		albums, _, e := subsonicAlbums(ctx, tx, actor, albumQuery{ArtistID: id})
		if e != nil {
			return fail(e)
		}
		if len(albums) == 0 {
			return fail(&subsonicError{70, "Artist not found"})
		}
		if endpoint == "getArtist" {
			return data("artist", map[string]any{"id": id, "name": name, "albumCount": len(albums), "album": subsonicAlbumList(albums)})
		}
		info := map[string]any{}
		if len(profile) > 0 {
			if e = tracksDecode(profile, &info); e != nil {
				return fail(e)
			}
		}
		musicBrainz := ""
		if mbid != nil {
			musicBrainz = *mbid
		}
		key := "artistInfo"
		if strings.HasSuffix(endpoint, "2") {
			key += "2"
		}
		return data(key, map[string]any{"similarArtist": []any{}, "musicBrainzId": musicBrainz, "biography": subsonicValue(info["biography"]), "largeImageUrl": subsonicValue(info["image_url"])})
	case "getAlbum", "getSong":
		q := tracksQuery{Limit: 5000}
		id := subsonicParam(p, "id")
		if endpoint == "getAlbum" {
			q.ReleaseID = id
		} else {
			q.AssetIDs = []string{id}
		}
		rows, e := subsonicSongs(ctx, tx, actor, q)
		if e != nil {
			return fail(e)
		}
		if len(rows) == 0 {
			return fail(&subsonicError{70, "Music not found"})
		}
		if endpoint == "getSong" {
			return data("song", subsonicSong(rows[0]))
		}
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := rows[i], rows[j]
			for _, field := range []string{"disc_number", "track_number"} {
				left, right := subsonicInt(a.Metadata[field]), subsonicInt(b.Metadata[field])
				if field == "disc_number" {
					if left == 0 {
						left = 1
					}
					if right == 0 {
						right = 1
					}
				}
				if left != right {
					return left < right
				}
			}
			left, right := normalized(subsonicValue(a.Metadata["title"])), normalized(subsonicValue(b.Metadata["title"]))
			if left != right {
				return left < right
			}
			return a.ID < b.ID
		})
		albums, _, e := subsonicAlbums(ctx, tx, actor, albumQuery{})
		if e != nil {
			return fail(e)
		}
		for _, a := range albums {
			if a["id"] == rows[0].ReleaseID {
				album := subsonicAlbum(a)
				album["song"] = subsonicSongList(rows)
				return data("album", album)
			}
		}
		return fail(&subsonicError{70, "Album not found"})
	case "getAlbumList", "getAlbumList2":
		return s.subsonicAlbumPage(ctx, tx, actor, endpoint, p)
	case "getGenres":
		albums, _, e := subsonicAlbums(ctx, tx, actor, albumQuery{})
		if e != nil {
			return fail(e)
		}
		genres := map[string]map[string]any{}
		order := []string{}
		for _, album := range albums {
			for _, name := range subsonicStrings(album["genres"]) {
				g, ok := genres[name]
				if !ok {
					g = map[string]any{"value": name, "songCount": int64(0), "albumCount": int64(0)}
					genres[name] = g
					order = append(order, name)
				}
				g["songCount"] = g["songCount"].(int64) + subsonicInt(album["count"])
				g["albumCount"] = g["albumCount"].(int64) + 1
			}
		}
		values := []any{}
		for _, name := range order {
			values = append(values, genres[name])
		}
		return data("genres", map[string]any{"genre": values})
	case "search2", "search3":
		query := strings.Trim(subsonicParam(p, "query"), `"`)
		counts, offsets := map[string]int{}, map[string]int{}
		for _, kind := range []string{"artist", "album", "song"} {
			n, e := subsonicNumber(p, kind+"Count", 20, 5000)
			if e != nil {
				return fail(e)
			}
			counts[kind] = n
			n, e = subsonicNumber(p, kind+"Offset", 0, 10000000)
			if e != nil {
				return fail(e)
			}
			offsets[kind] = n
		}
		values := map[string]any{"artist": []any{}, "album": []any{}, "song": []any{}}
		if n := counts["artist"]; n > 0 {
			artists, e := subsonicArtistList(ctx, tx, actor, artistQuery{Query: query, Limit: n, Offset: offsets["artist"]})
			if e != nil {
				return fail(e)
			}
			values["artist"] = artists
		}
		if n := counts["album"]; n > 0 {
			albums, _, e := subsonicAlbums(ctx, tx, actor, albumQuery{Query: query, Sort: "title", Limit: n, Offset: offsets["album"]})
			if e != nil {
				return fail(e)
			}
			values["album"] = subsonicAlbumList(albums)
		}
		if n := counts["song"]; n > 0 {
			rows, e := subsonicSongs(ctx, tx, actor, tracksQuery{Query: query, Limit: int64(n), Offset: int64(offsets["song"])})
			if e != nil {
				return fail(e)
			}
			values["song"] = subsonicSongList(rows)
		}
		return data("searchResult"+endpoint[len(endpoint)-1:], values)
	case "getStarred", "getStarred2":
		rows, e := subsonicSongs(ctx, tx, actor, tracksQuery{Limit: 1000000, Rule: &tracksRule{Kind: "condition", Field: "favorite", Op: "eq", Value: true}})
		if e != nil {
			return fail(e)
		}
		key := "starred"
		if strings.HasSuffix(endpoint, "2") {
			key += "2"
		}
		return data(key, map[string]any{"artist": []any{}, "album": []any{}, "song": subsonicSongList(rows)})
	case "getRandomSongs", "getSongsByGenre":
		q := tracksQuery{SortBy: "title"}
		if genre := subsonicParam(p, "genre"); genre != "" {
			q.Rule = &tracksRule{Kind: "condition", Field: "genre", Op: "eq", Value: genre}
		}
		sizeKey, key := "size", "randomSongs"
		if endpoint == "getSongsByGenre" {
			sizeKey, key = "count", "songsByGenre"
		}
		size, e := subsonicNumber(p, sizeKey, 10, 500)
		if e != nil {
			return fail(e)
		}
		offset, e := subsonicNumber(p, "offset", 0, 10000000)
		if e != nil {
			return fail(e)
		}
		plan, e := newTracksPlan(actor, actor.Libraries, q, time.Now())
		if e != nil {
			return fail(e)
		}
		order := "random()"
		if endpoint == "getSongsByGenre" {
			order = "f.id"
		}
		limit, skip := plan.bind(size), plan.bind(offset)
		result, e := tx.Query(ctx, plan.statement("f.id", " ORDER BY "+order+" LIMIT "+limit+" OFFSET "+skip), plan.args...)
		if e != nil {
			return fail(e)
		}
		ids := []string{}
		for result.Next() {
			var id string
			if e = result.Scan(&id); e != nil {
				result.Close()
				return fail(e)
			}
			ids = append(ids, id)
		}
		e = result.Err()
		result.Close()
		if e != nil {
			return fail(e)
		}
		rows := []tracksItem{}
		if len(ids) > 0 {
			rows, e = subsonicSongs(ctx, tx, actor, tracksQuery{AssetIDs: ids, Limit: int64(max(1, size))})
			if e != nil {
				return fail(e)
			}
		}
		return data(key, map[string]any{"song": subsonicSongList(rows)})
	case "star", "unstar", "setRating":
		e := subsonicWriteState(ctx, tx, actor, endpoint, p)
		return map[string]any{}, nil, e
	case "scrobble":
		e := subsonicScrobble(ctx, tx, actor, p)
		return map[string]any{}, nil, e
	case "savePlayQueue", "getPlayQueue":
		return subsonicQueue(ctx, tx, actor, endpoint, p)
	case "createPlaylist", "updatePlaylist", "deletePlaylist", "getPlaylist", "getPlaylists":
		return subsonicPlaylists(ctx, tx, actor, endpoint, p)
	case "getNowPlaying":
		return data("nowPlaying", map[string]any{"entry": []any{}})
	case "getInternetRadioStations":
		return data("internetRadioStations", map[string]any{"internetRadioStation": []any{}})
	case "getScanStatus":
		var count int64
		e := tx.QueryRow(ctx, `SELECT count(*) FROM file_assets WHERE library_id=ANY($1::varchar[]) AND status='available'`, actor.Libraries).Scan(&count)
		if e != nil {
			return fail(e)
		}
		return data("scanStatus", map[string]any{"scanning": false, "count": count})
	default:
		return fail(&subsonicError{0, "Endpoint is not supported: " + endpoint})
	}
}

func (s *server) serveSubsonic(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/rest/") || strings.Contains(strings.TrimPrefix(r.URL.Path, "/rest/"), "/") {
		return false
	}
	if r.Method != "GET" && r.Method != "POST" && r.Method != "HEAD" {
		return false
	}
	p, e := url.ParseQuery(r.URL.RawQuery)
	if e != nil {
		subsonicEnvelope(w, r, nil, subsonicInvalid("Invalid parameters"))
		return true
	}
	if r.Method == "POST" {
		kind, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if e != nil || kind != "application/x-www-form-urlencoded" {
			subsonicEnvelope(w, r, nil, subsonicInvalid("Use form POST"))
			return true
		}
		raw, e := io.ReadAll(io.LimitReader(r.Body, 65537))
		if e != nil || len(raw) > 65536 {
			subsonicEnvelope(w, r, nil, subsonicInvalid("Request too large"))
			return true
		}
		if !utf8.Valid(raw) {
			subsonicEnvelope(w, r, nil, subsonicInvalid("Invalid parameters"))
			return true
		}
		form, e := url.ParseQuery(string(raw))
		if e != nil {
			subsonicEnvelope(w, r, nil, subsonicInvalid("Invalid parameters"))
			return true
		}
		for key, values := range form {
			p[key] = append(p[key], values...)
		}
	}
	// Only format is copied to response URL. Never log or redirect credentials.
	reply := r.Clone(r.Context())
	copyURL := *r.URL
	reply.URL = &copyURL
	reply.URL.RawQuery = url.Values{"f": []string{subsonicParam(p, "f")}}.Encode()
	endpoint := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/rest/"), ".view")
	if endpoint == "getOpenSubsonicExtensions" {
		subsonicEnvelope(w, reply, map[string]any{"openSubsonicExtensions": []any{map[string]any{"name": "apiKeyAuthentication", "versions": []any{1}}, map[string]any{"name": "formPost", "versions": []any{1}}}}, nil)
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	if s.pool == nil {
		subsonicEnvelope(w, reply, nil, errors.New("database unavailable"))
		return true
	}
	tx, e := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if e != nil {
		subsonicEnvelope(w, reply, nil, e)
		return true
	}
	defer tx.Rollback(ctx)
	actor, auth, e := s.subsonicAuthenticate(ctx, tx, p)
	if e != nil {
		subsonicEnvelope(w, reply, nil, e)
		return true
	}
	if endpoint == "stream" || endpoint == "download" || endpoint == "getCoverArt" || endpoint == "getLyricsBySongId" {
		if e = tx.Commit(ctx); e != nil {
			subsonicEnvelope(w, reply, nil, e)
			return true
		}
		s.subsonicMedia(w, reply, auth, endpoint, p)
		return true
	}
	data, headers, e := s.runSubsonic(ctx, tx, actor, endpoint, p)
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e == nil {
		for key, values := range headers {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
	}
	subsonicEnvelope(w, reply, data, e)
	return true
}

// UUIDv5 keeps existing Python scrobble deduplication keys across the cutover.
