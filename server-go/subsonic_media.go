package main

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/jackc/pgx/v5"
)

func (s *server) subsonicMedia(w http.ResponseWriter, r *http.Request, authorization, endpoint string, p url.Values) {
	id := subsonicParam(p, "id")
	fail := func(e error) { subsonicEnvelope(w, r, nil, e) }
	mediaRequest := r.Clone(r.Context())
	mediaRequest.Header = r.Header.Clone()
	mediaRequest.Header.Set("Authorization", authorization)
	copyURL := *r.URL
	mediaRequest.URL = &copyURL
	mediaRequest.URL.RawQuery = ""
	if mediaRequest.Method == "POST" {
		mediaRequest.Method = "GET"
	}
	if endpoint == "getCoverArt" {
		size, e := subsonicNumber(p, "size", 384, 960)
		if e != nil {
			fail(e)
			return
		}
		if size <= 384 {
			size = 384
		} else {
			size = 960
		}
		if s.artwork == nil {
			fail(&subsonicError{0, "Artwork service unavailable"})
			return
		}
		art, user, e := s.artworkDocument(r.Context(), authorization, id, "", false, size)
		if e != nil {
			fail(e)
			return
		}
		writeArtworkResponse(w, mediaRequest, art.data, art.mime, size, false, user)
		return
	}
	if endpoint == "getLyricsBySongId" {
		document, e := s.lyricsDocument(r.Context(), authorization, id, "", false)
		if e != nil {
			fail(e)
			return
		}
		lines := []any{}
		synced := tracksTruth(document["synced"])
		if synced {
			for _, v := range document["lines"].([]any) {
				row := v.(map[string]any)
				seconds, _ := playbackNumber(row["time"])
				lines = append(lines, map[string]any{"value": row["text"], "start": int64(seconds * 1000)})
			}
		} else {
			for _, line := range lyricsSplitLines(subsonicValue(document["text"])) {
				lines = append(lines, map[string]any{"value": line})
			}
		}
		values := []any{}
		if len(lines) > 0 {
			values = append(values, map[string]any{"lang": "und", "synced": synced, "line": lines})
		}
		subsonicEnvelope(w, r, map[string]any{"lyricsList": map[string]any{"structuredLyrics": values}}, nil)
		return
	}
	rate, e := subsonicNumber(p, "maxBitRate", 0, 320)
	if e != nil {
		fail(e)
		return
	}
	mediaRequest.URL.Path = "/api/assets/" + id + "/stream"
	input, _, e := s.openMedia(mediaRequest, id, "stream")
	if e != nil {
		fail(e)
		return
	}
	if input.file != nil {
		defer input.file.Close()
	}
	if endpoint == "stream" && rate > 0 && subsonicParam(p, "format") != "raw" {
		start, e := subsonicNumber(p, "timeOffset", 0, 86400)
		if e != nil {
			fail(e)
			return
		}
		if s.playback == nil || s.playback.transcode == nil {
			fail(&subsonicError{0, "Transcoder unavailable"})
			return
		}
		// Reuse the validated MP3 profile. Select the nearest supported ceiling so
		// unusual Subsonic caps never cause an unsupported FFmpeg command.
		kbps := 64
		for _, value := range []int{64, 96, 128, 160, 192, 256, 320} {
			if value <= rate {
				kbps = value
			}
		}
		if rate < 64 {
			fail(subsonicInvalid("Invalid maxBitRate"))
			return
		}
		tx, e := s.pool.BeginTx(r.Context(), pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if e != nil {
			fail(e)
			return
		}
		actor, e := s.authenticate(r.Context(), tx, authorization)
		var asset mediaAsset
		if e == nil {
			asset, e = readMediaAsset(r.Context(), tx, id)
		}
		if e == nil && !hasLibrary(actor.Libraries, asset.Library) {
			e = &subsonicError{70, "Music not found"}
		}
		var sourceRate *float64
		if e == nil {
			e = tx.QueryRow(r.Context(), `SELECT (tags->>'sample_rate')::double precision FROM file_assets WHERE id=$1`, id).Scan(&sourceRate)
		}
		_ = tx.Rollback(r.Context())
		if e != nil {
			fail(e)
			return
		}
		sampleRate := 44100
		if sourceRate != nil && *sourceRate >= 8000 {
			ceiling := min(*sourceRate, 48000)
			sampleRate = 8000
			for _, value := range []int{8000, 11025, 12000, 16000, 22050, 24000, 32000, 44100, 48000} {
				if float64(value) <= ceiling {
					sampleRate = value
				}
			}
		}
		if sampleRate < 32000 && kbps > 160 {
			kbps = 160
		}
		profile := map[string]any{"codec": "mp3", "kbps": kbps, "sample_rate": sampleRate, "channels": 2}
		revision := asset.Revision
		if input.remote != nil {
			revision = input.remote.revision
		}
		if revision == "" {
			nonce, e := documentID()
			if e != nil {
				fail(e)
				return
			}
			revision = "unhashed:" + nonce
		}
		if input.remote != nil {
			e = s.playback.transcode.serveRemote(w, mediaRequest, input.remote, revision, profile, float64(start))
		} else {
			e = s.playback.transcode.serve(w, mediaRequest, input.file, revision, profile, float64(start))
		}
		if e != nil {
			fail(e)
		}
		return
	}
	if input.remote != nil {
		if e = input.remote.serve(w, mediaRequest); e != nil {
			var failure *mediaFailure
			if errors.As(e, &failure) {
				fail(e)
			} else {
				panic(http.ErrAbortHandler)
			}
		}
	} else {
		serveOriginal(w, mediaRequest, input.file)
	}
}
