package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

//go:embed subsonic_auth_fixture.json
var subsonicAuthFixture []byte

//go:embed subsonic_scrobble_fixture.json
var subsonicScrobbleFixture []byte

func TestSubsonicActualPythonScrobbleKeys(t *testing.T) {
	var cases []struct {
		Milliseconds int64
		Stamp        string
		Event        string `json:"event_id"`
	}
	if e := json.Unmarshal(subsonicScrobbleFixture, &cases); e != nil {
		t.Fatal(e)
	}
	for _, c := range cases {
		seconds := float64(c.Milliseconds) / 1000
		whole, fraction := math.Modf(seconds)
		stamp := time.Unix(int64(whole), int64(math.RoundToEven(fraction*1e6))*1000)
		text := subsonicPythonStamp(stamp)
		key := subsonicUUID5("musiccore:subsonic:synthetic-reader:synthetic-client:" + sourcePlaylistTestAsset + ":" + text)
		if text != c.Stamp || key != c.Event {
			t.Fatalf("Python scrobble key differs for %d: %s %s", c.Milliseconds, text, key)
		}
	}
}

func TestSubsonicActualPythonAuthPostgres(t *testing.T) {
	_, s, _ := sourcePlaylistPostgresFixture(t)
	var cases []struct {
		Name, Endpoint, Method, Body string
		ContentType                  string `json:"content_type"`
		Params, Query                map[string]any
		Expected                     json.RawMessage
	}
	if e := json.Unmarshal(subsonicAuthFixture, &cases); e != nil {
		t.Fatal(e)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			query := url.Values{}
			for k, v := range c.Query {
				query.Set(k, subsonicValue(v))
			}
			request := httptest.NewRequest(c.Method, "/rest/"+c.Endpoint+".view?"+query.Encode(), strings.NewReader(c.Body))
			if c.Method == "POST" {
				request.Header.Set("Content-Type", c.ContentType)
			}
			response := httptest.NewRecorder()
			s.ServeHTTP(response, request)
			if response.Code != 200 {
				t.Fatalf("standard status %d: %s", response.Code, response.Body)
			}
			var actual, expected any
			if e := json.Unmarshal(response.Body.Bytes(), &actual); e != nil {
				t.Fatal(e)
			}
			_ = json.Unmarshal(c.Expected, &expected)
			if !reflect.DeepEqual(actual, expected) {
				t.Fatalf("Python authentication contract differs\n%s\n%s", response.Body, c.Expected)
			}
		})
	}
}

func TestSubsonicPostgresHTTP(t *testing.T) {
	ctx, s, _ := sourcePlaylistPostgresFixture(t)
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(root, "synthetic.wav")
	transcodeWriteWAV(t, path)
	if e = os.WriteFile(filepath.Join(root, "synthetic.lrc"), []byte("[00:01]first\n[00:02]second"), 0600); e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	stat, e := os.Stat(path)
	if e != nil {
		t.Fatal(e)
	}
	directory, identity, validate, e := standaloneRegistrationRoot(root, root)
	if e != nil {
		t.Fatal(e)
	}
	if e = validate(); e != nil {
		directory.Close()
		t.Fatal(e)
	}
	directory.Close()
	hash := sha256.Sum256(data)
	scanJobsSQL(t, ctx, s.pool, `DELETE FROM remote_assets`)
	scanJobsSQL(t, ctx, s.pool, `UPDATE libraries SET root=$2,root_identity=$3 WHERE id=$1`, sourcePlaylistTestLibrary, root, identity)
	tags := `{"title":"Synthetic one","album":"Synthetic album","artist":["Synthetic artist"],"genre":["Synthetic genre"],"year":2001,"duration":2,"codec":"WAV","sample_rate":44100,"track_number":1}`
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET relative_path='synthetic.wav',size=$2,mtime_ns=$3,content_hash=$4,tags=$5 WHERE id=$1`, sourcePlaylistTestAsset, strconv.FormatInt(stat.Size(), 10), strconv.FormatInt(stat.ModTime().UnixNano(), 10), hex.EncodeToString(hash[:]), []byte(tags))
	artist := "00000000-0000-4000-8000-000000000111"
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO artists(id,name,name_key,musicbrainz_id) VALUES($1,'Synthetic artist','synthetic artist',null)`, artist)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO artist_profiles(artist_id,"values",updated_at) VALUES($1,'{"biography":"Synthetic biography"}','2000')`, artist)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO track_artists(asset_id,role,"position",release_track_id,artist_id,credited_name,name_key,source) VALUES($1,'primary',0,$1,$2,'Synthetic artist','synthetic artist','tags')`, sourcePlaylistTestAsset, artist)
	credits, _ := json.Marshal(map[string]any{"artist": []string{"Synthetic artist"}, "artist_ids": []string{artist}})
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO artist_indexes(asset_id,source_hash,"values",file_credits,version) VALUES($1,'synthetic',$2,'{}',1)`, sourcePlaylistTestAsset, credits)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO catalog_index(asset_id,title,artist,album,texts) VALUES($1,'synthetic one','synthetic artist','synthetic album','{"genre":["synthetic genre"]}')`, sourcePlaylistTestAsset)
	if binary, _ := transcodeRemoteTools(t); binary != "" {
		encoder, e := newTranscoder(transcodeConfig{Directory: filepath.Join(t.TempDir(), "transcodes"), Binary: binary, CacheBytes: 16 << 20, MaxJobs: 2})
		if e != nil {
			t.Fatal(e)
		}
		defer encoder.close()
		s.playback = &playbackRuntime{transcode: encoder}
	}
	owner := httptest.NewServer(s)
	defer owner.Close()
	base := url.Values{"apiKey": []string{sourcePlaylistTestReader}, "f": []string{"json"}, "c": []string{"synthetic-client"}}
	api := func(endpoint string, extra url.Values, want string) map[string]any {
		t.Helper()
		p := url.Values{}
		for k, v := range base {
			p[k] = v
		}
		for k, v := range extra {
			p[k] = v
		}
		response, e := owner.Client().Get(owner.URL + "/rest/" + endpoint + ".view?" + p.Encode())
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		raw, e := io.ReadAll(response.Body)
		if e != nil {
			t.Fatal(e)
		}
		if response.StatusCode != 200 {
			t.Fatalf("%s HTTP %d: %s", endpoint, response.StatusCode, raw)
		}
		var envelope map[string]map[string]any
		if e = json.Unmarshal(raw, &envelope); e != nil {
			t.Fatalf("%s: %v: %s", endpoint, e, raw)
		}
		body := envelope["subsonic-response"]
		if body["status"] != want {
			t.Fatalf("%s: %s", endpoint, raw)
		}
		return body
	}
	ids := url.Values{"id": []string{sourcePlaylistTestAsset}}
	api("ping", nil, "ok")
	api("getLicense", nil, "ok")
	api("getMusicFolders", nil, "ok")
	api("getArtists", nil, "ok")
	api("getIndexes", nil, "ok")
	api("getArtist", url.Values{"id": []string{artist}}, "ok")
	info := api("getArtistInfo2", url.Values{"id": []string{artist}}, "ok")
	if info["artistInfo2"].(map[string]any)["biography"] != "Synthetic biography" {
		t.Fatal(info)
	}
	album := api("getAlbum", ids, "ok")["album"].(map[string]any)
	if len(album["song"].([]any)) != 1 {
		t.Fatal(album)
	}
	api("getSong", ids, "ok")
	api("search3", url.Values{"query": []string{"Synthetic"}}, "ok")
	api("search2", url.Values{"songCount": []string{"0"}, "albumCount": []string{"0"}, "artistCount": []string{"0"}}, "ok")
	api("getGenres", nil, "ok")
	api("getSongsByGenre", url.Values{"genre": []string{"Synthetic genre"}}, "ok")
	api("getRandomSongs", nil, "ok")
	api("getRandomSongs", url.Values{"size": []string{"0"}}, "ok")
	api("star", ids, "ok")
	api("setRating", url.Values{"id": []string{sourcePlaylistTestAsset}, "rating": []string{"4"}}, "ok")
	song := api("getSong", ids, "ok")["song"].(map[string]any)
	if song["userRating"] != float64(4) {
		t.Fatal(song)
	}
	starred := api("getStarred2", nil, "ok")["starred2"].(map[string]any)
	if len(starred["song"].([]any)) != 1 {
		t.Fatal(starred)
	}
	api("unstar", ids, "ok")
	api("getStarred", nil, "ok")
	scrobbles := url.Values{"id": []string{sourcePlaylistTestAsset}, "time": []string{"1700000000000"}}
	api("scrobble", scrobbles, "ok")
	api("scrobble", scrobbles, "ok")
	song = api("getSong", ids, "ok")["song"].(map[string]any)
	if song["playCount"] != float64(1) {
		t.Fatal("scrobble replay counted twice", song)
	}
	api("scrobble", url.Values{"id": []string{sourcePlaylistTestAsset, "missing"}, "time": []string{"1700000001000", "1700000001000"}}, "failed")
	var count int
	if e = s.pool.QueryRow(ctx, `SELECT count(*) FROM listen_events`).Scan(&count); e != nil || count != 1 {
		t.Fatal("partial scrobble batch persisted", count, e)
	}
	for _, kind := range []string{"newest", "alphabeticalByArtist", "alphabeticalByName", "random", "byGenre", "starred", "highest", "frequent", "recent", "byYear"} {
		api("getAlbumList2", url.Values{"type": []string{kind}}, "ok")
	}
	created := api("createPlaylist", url.Values{"name": []string{"Synthetic external"}, "songId": []string{sourcePlaylistTestAsset, sourcePlaylistTestAsset}}, "ok")["playlist"].(map[string]any)
	pid := created["id"].(string)
	if created["songCount"] != float64(2) {
		t.Fatal("standard duplicate playlist differs", created)
	}
	api("updatePlaylist", url.Values{"playlistId": []string{pid}, "songIndexToRemove": []string{"0"}, "songIdToAdd": []string{sourcePlaylistTestAsset}, "name": []string{"Changed"}}, "ok")
	api("getPlaylists", nil, "ok")
	api("getPlaylist", url.Values{"id": []string{pid}}, "ok")
	api("deletePlaylist", url.Values{"id": []string{pid}}, "ok")
	queue := url.Values{"id": []string{sourcePlaylistTestAsset, sourcePlaylistTestAsset}, "current": []string{sourcePlaylistTestAsset}, "position": []string{"41250"}}
	api("savePlayQueue", queue, "ok")
	restored := api("getPlayQueue", nil, "ok")["playQueue"].(map[string]any)
	if len(restored["entry"].([]any)) != 2 || restored["position"] != float64(41250) {
		t.Fatal(restored)
	}
	api("savePlayQueue", url.Values{"id": []string{sourcePlaylistTestAsset}, "current": []string{"missing"}}, "failed")
	api("getNowPlaying", nil, "ok")
	api("getInternetRadioStations", nil, "ok")
	api("getScanStatus", nil, "ok")
	lyrics := api("getLyricsBySongId", ids, "ok")["lyricsList"].(map[string]any)
	line := lyrics["structuredLyrics"].([]any)[0].(map[string]any)["line"].([]any)[0].(map[string]any)
	if line["value"] != "first" || line["start"] != float64(1000) {
		t.Fatal("standard lyrics differ", lyrics)
	}
	stream := func(endpoint string, p url.Values, rangeHeader string) (int, []byte) {
		t.Helper()
		if !p.Has("apiKey") {
			p.Set("apiKey", sourcePlaylistTestReader)
		}
		if !p.Has("id") {
			p.Set("id", sourcePlaylistTestAsset)
		}
		r, e := http.NewRequest("GET", owner.URL+"/rest/"+endpoint+".view?"+p.Encode(), nil)
		if e != nil {
			t.Fatal(e)
		}
		r.Header.Set("Range", rangeHeader)
		response, e := owner.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		raw, e := io.ReadAll(response.Body)
		if e != nil {
			t.Fatal(e)
		}
		return response.StatusCode, raw
	}
	status, raw := stream("stream", url.Values{"format": []string{"raw"}}, "bytes=0-99")
	if status != 206 || !bytes.Equal(raw, data[:100]) {
		t.Fatal("standard raw Range differs", status)
	}
	status, raw = stream("download", url.Values{}, "bytes=0-99")
	if status != 206 || !bytes.Equal(raw, data[:100]) {
		t.Fatal("standard download differs", status)
	}
	if s.playback != nil {
		status, raw = stream("stream", url.Values{"maxBitRate": []string{"128"}}, "")
		if status != 200 || len(raw) < 100 || bytes.Equal(raw[:4], data[:4]) {
			t.Fatal("standard MP3 transform failed", status, len(raw))
		}
	}
	response, e := owner.Client().Get(owner.URL + "/rest/ping.view?apiKey=" + sourcePlaylistTestReader)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ = io.ReadAll(response.Body)
	_ = response.Body.Close()
	var xmlBody struct {
		XMLName xml.Name
		Status  string `xml:"status,attr"`
	}
	if e = xml.Unmarshal(raw, &xmlBody); e != nil || xmlBody.Status != "ok" || xmlBody.XMLName.Space != "http://subsonic.org/restapi" {
		t.Fatal("standard XML envelope differs", e, string(raw))
	}
	const otherKey = "synthetic-second-subsonic-reader"
	const privateLibrary = "00000000-0000-4000-8000-000000000121"
	const privateAsset = "00000000-0000-4000-8000-000000000122"
	privateRoot, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	privateData := bytes.Clone(data)
	privateData[44] = 7
	privatePath := filepath.Join(privateRoot, "private.wav")
	if e = os.WriteFile(privatePath, privateData, 0600); e != nil {
		t.Fatal(e)
	}
	privateStat, e := os.Stat(privatePath)
	if e != nil {
		t.Fatal(e)
	}
	privateDirectory, privateIdentity, validatePrivate, e := standaloneRegistrationRoot(privateRoot, privateRoot)
	if e != nil {
		t.Fatal(e)
	}
	e = validatePrivate()
	privateDirectory.Close()
	if e != nil {
		t.Fatal(e)
	}
	privateHash := sha256.Sum256(privateData)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO libraries(id,name,root,root_identity,status,scan_report,catalog_revision) VALUES($1,'Restricted synthetic',$2,$3,'complete','{}',1)`, privateLibrary, privateRoot, privateIdentity)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO recordings(id) VALUES($1)`, privateAsset)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO releases(id,library_id,grouping_key,title) VALUES($1,$2,'restricted','Restricted synthetic')`, privateAsset, privateLibrary)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO release_tracks(id,release_id,recording_id) VALUES($1,$1,$1)`, privateAsset)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,tags,raw_tags,search_text,added_at) VALUES($1,$2,$1,'private.wav',$3,$4,$5,'available',$6,'{}','restricted','2000')`, privateAsset, privateLibrary, strconv.FormatInt(privateStat.Size(), 10), strconv.FormatInt(privateStat.ModTime().UnixNano(), 10), hex.EncodeToString(privateHash[:]), []byte(`{"title":"Restricted synthetic","duration":2,"codec":"WAV"}`))
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO catalog_index(asset_id,title,artist,album,texts) VALUES($1,'restricted synthetic','','restricted synthetic','{}')`, privateAsset)
	digest := sha256.Sum256([]byte(otherKey))
	grants, _ := json.Marshal([]string{sourcePlaylistTestLibrary, privateLibrary})
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO api_tokens(id,user_id,digest,library_ids,revoked) VALUES($1,'synthetic-other',$2,$3,false)`, "00000000-0000-4000-8000-000000000123", hex.EncodeToString(digest[:]), grants)
	other := func(endpoint string, p url.Values, want string) map[string]any {
		t.Helper()
		params := url.Values{"apiKey": {otherKey}}
		for k, v := range p {
			params[k] = v
		}
		return api(endpoint, params, want)
	}
	privateID := url.Values{"id": {privateAsset}}
	api("getSong", privateID, "failed")
	api("stream", privateID, "failed")
	other("getSong", privateID, "ok")
	status, raw = stream("download", url.Values{"apiKey": {otherKey}, "id": {privateAsset}}, "bytes=40-49")
	if status != 206 || !bytes.Equal(raw, privateData[40:50]) {
		t.Fatal("second account original Range differs", status)
	}
	other("setRating", url.Values{"id": {sourcePlaylistTestAsset}, "rating": {"2"}}, "ok")
	other("star", ids, "ok")
	other("scrobble", scrobbles, "ok")
	other("scrobble", scrobbles, "ok")
	readerSong := api("getSong", ids, "ok")["song"].(map[string]any)
	otherSong := other("getSong", ids, "ok")["song"].(map[string]any)
	if readerSong["userRating"] != float64(4) || otherSong["userRating"] != float64(2) ||
		readerSong["playCount"] != float64(1) || otherSong["playCount"] != float64(1) ||
		readerSong["starred"] != nil || otherSong["starred"] == nil {
		t.Fatal("shared song state crossed account boundaries", readerSong, otherSong)
	}
	readerList := api("createPlaylist", url.Values{"name": {"Reader list"}, "songId": {sourcePlaylistTestAsset}}, "ok")["playlist"].(map[string]any)
	otherList := other("createPlaylist", url.Values{"name": {"Other list"}, "songId": {privateAsset}}, "ok")["playlist"].(map[string]any)
	api("getPlaylist", url.Values{"id": {otherList["id"].(string)}}, "failed")
	other("getPlaylist", url.Values{"id": {readerList["id"].(string)}}, "failed")
	for _, result := range []struct {
		rows map[string]any
		id   any
	}{{api("getPlaylists", nil, "ok"), readerList["id"]}, {other("getPlaylists", nil, "ok"), otherList["id"]}} {
		items := result.rows["playlists"].(map[string]any)["playlist"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["id"] != result.id {
			t.Fatal("playlist list crossed account boundaries", items)
		}
	}
	other("savePlayQueue", url.Values{"id": {privateAsset}, "current": {privateAsset}, "position": {"2010"}}, "ok")
	if got := api("getPlayQueue", nil, "ok")["playQueue"].(map[string]any); got["position"] != float64(41250) || len(got["entry"].([]any)) != 2 {
		t.Fatal("other account replaced the reader queue", got)
	}
	scanJobsSQL(t, ctx, s.pool, `UPDATE api_tokens SET library_ids='[]' WHERE user_id='synthetic-reader'`)
	queueResult := api("getPlayQueue", nil, "ok")["playQueue"].(map[string]any)
	if len(queueResult["entry"].([]any)) != 0 || queueResult["position"] != float64(0) {
		t.Fatal("queue persisted authority", queueResult)
	}
	api("getSong", ids, "failed")
	scanJobsSQL(t, ctx, s.pool, `UPDATE api_tokens SET revoked=true WHERE user_id='synthetic-reader'`)
	revoked := api("ping", nil, "failed")
	if revoked["error"].(map[string]any)["code"] != float64(44) {
		t.Fatal(revoked)
	}
	if got := other("getPlayQueue", nil, "ok")["playQueue"].(map[string]any); got["current"] != privateAsset || got["position"] != float64(2010) {
		t.Fatal("reader revocation changed the other account queue", got)
	}
}
