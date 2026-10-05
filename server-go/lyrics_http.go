package main

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"compress/gzip"
)

// The field order is part of the offline digest, unlike the sorted manifest.
func lyricsJSON(document map[string]any) (string, error) {
	var body strings.Builder
	body.WriteByte('{')
	for i, key := range []string{"source", "synced", "lines", "text"} {
		if i > 0 {
			body.WriteByte(',')
		}
		body.WriteString(`"` + key + `":`)
		if key != "lines" {
			value, err := offlineManifestJSON(document[key])
			if err != nil {
				return "", err
			}
			body.WriteString(value)
			continue
		}
		lines, ok := document[key].([]any)
		if !ok {
			return "", errors.New("invalid lyrics lines")
		}
		body.WriteByte('[')
		for j, raw := range lines {
			line, ok := raw.(map[string]any)
			if !ok {
				return "", errors.New("invalid lyric line")
			}
			if j > 0 {
				body.WriteByte(',')
			}
			timestamp, err := offlineManifestJSON(line["time"])
			if err != nil {
				return "", err
			}
			text, err := offlineManifestJSON(line["text"])
			if err != nil {
				return "", err
			}
			body.WriteString(`{"time":` + timestamp + `,"text":` + text + `}`)
		}
		body.WriteByte(']')
	}
	body.WriteByte('}')
	return body.String(), nil
}

func remoteLyricsFailure() error {
	return mediaError(502, "원격 가사를 불러오지 못했습니다. 저장소 연결을 확인하세요.")
}

func (source *remoteMedia) lyrics(parent context.Context) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	if source.runtime != nil {
		owned, release, err := source.runtime.requestContext(ctx)
		if err != nil {
			return nil, err
		}
		defer release()
		ctx = owned
	}
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, remoteLyricsFailure()
	}
	salt := hex.EncodeToString(random[:])
	token := md5.Sum([]byte(source.password + salt)) // Existing Subsonic wire protocol.
	form := url.Values{"u": {source.username}, "t": {hex.EncodeToString(token[:])}, "s": {salt}, "v": {"1.16.1"}, "c": {"MusicCore"}, "f": {"json"}, "id": {source.externalID}}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, source.base+"/rest/getLyricsBySongId.view", strings.NewReader(form.Encode()))
	if err != nil || source.client == nil {
		return nil, remoteLyricsFailure()
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept-Encoding", "identity")
	client := *source.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(r)
	if err != nil {
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, remoteLyricsFailure()
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, remoteLyricsFailure()
	}
	var reader io.Reader = response.Body
	switch strings.ToLower(strings.TrimSpace(response.Header.Get("Content-Encoding"))) {
	case "", "identity":
	case "gzip":
		compressed, err := gzip.NewReader(io.LimitReader(response.Body, (8<<20)+1))
		if err != nil {
			return nil, remoteLyricsFailure()
		}
		defer compressed.Close()
		reader = compressed
	default:
		return nil, remoteLyricsFailure()
	}
	raw, err := io.ReadAll(io.LimitReader(reader, (8<<20)+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(raw) > 8<<20 || !documentJSONUnicode(raw) {
		return nil, remoteLyricsFailure()
	}
	var envelope map[string]any
	if tracksDecode(raw, &envelope) != nil {
		return nil, remoteLyricsFailure()
	}
	root, ok := envelope["subsonic-response"].(map[string]any)
	if !ok || root["status"] != "ok" {
		return nil, remoteLyricsFailure()
	}
	document, err := normalizeRemoteLyrics(root)
	if err != nil {
		return nil, remoteLyricsFailure()
	}
	return document, nil
}

func lyricsOfflineVersion(state offlineState, revision string) error {
	if state.asset.Remote {
		if !offlineValid(state.verified, state.asset.Revision, state.generation, float64(time.Now().UnixNano())/1e9, false) || state.verified.Digest != revision {
			return &coreHTTPError{409, "원격 원본 버전이 변경됐습니다. 오프라인 목록을 갱신하세요."}
		}
	} else if state.asset.Revision != revision {
		return &coreHTTPError{409, "다운로드할 원본 버전이 변경됐습니다. 목록을 갱신하세요."}
	}
	return nil
}

func (s *server) lyricsDocument(ctx context.Context, authorization, id, revision string, offline bool) (map[string]any, error) {
	state, err := s.readOfflineState(ctx, authorization, id)
	if err != nil {
		return nil, err
	}
	if offline {
		if err := lyricsOfflineVersion(state, revision); err != nil {
			return nil, err
		}
	}
	if !state.asset.Remote {
		return lyricsLocal(ctx, state.asset, offline)
	}
	// A network request holds no DB connection. Revalidate before returning data.
	document, err := state.media.lyrics(ctx)
	if err != nil {
		return nil, err
	}
	current, err := s.readOfflineState(ctx, authorization, id)
	if err != nil {
		return nil, err
	}
	if !current.asset.Remote || current.asset.Library != state.asset.Library || current.asset.Revision != state.asset.Revision || current.generation != state.generation ||
		current.media.externalID != state.media.externalID || current.media.base != state.media.base || current.media.username != state.media.username || current.media.password != state.media.password {
		return nil, &coreHTTPError{409, "저장소 목록이나 연결이 변경됐습니다. 다시 갱신하세요."}
	}
	if offline {
		if err := lyricsOfflineVersion(current, revision); err != nil {
			return nil, err
		}
	}
	return document, nil
}

func (s *server) serveLyrics(w http.ResponseWriter, r *http.Request) bool {
	if s.offline == nil || r.Method != "GET" {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	id, offline := "", false
	if len(parts) == 4 && parts[0] == "api" && parts[1] == "assets" && parts[3] == "lyrics" {
		id = parts[2]
	} else if len(parts) == 5 && parts[0] == "api" && parts[1] == "offline" && parts[2] == "assets" && parts[4] == "lyrics" {
		var err error
		id, err = playbackUUID(parts[3])
		if err != nil || !offlineHash.MatchString(r.URL.Query().Get("revision")) {
			return false // Detailed parameter validation stays a separate pilot gate.
		}
		offline = true
	}
	if id == "" {
		return false
	}
	document, err := s.lyricsDocument(r.Context(), r.Header.Get("Authorization"), id, r.URL.Query().Get("revision"), offline)
	if errors.Is(err, errMediaLegacy) || errors.Is(err, errOriginalUnsupported) {
		return false
	}
	if err != nil {
		var media *mediaFailure
		if errors.As(err, &media) {
			detail(w, media.status, media.message)
		} else {
			writeCoreFailure(w, r, err, "가사를 불러오지 못했습니다. 파일 또는 저장소 연결을 확인하세요.")
		}
		return true
	}
	data, err := lyricsJSON(document)
	if err != nil {
		detail(w, 503, "가사를 읽을 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if offline {
		hash := sha256.Sum256([]byte(data))
		digest := hex.EncodeToString(hash[:])
		w.Header().Set("X-Content-SHA256", digest)
		w.Header().Set("ETag", `"`+digest+`"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
	}
	_, _ = io.WriteString(w, data)
	return true
}
