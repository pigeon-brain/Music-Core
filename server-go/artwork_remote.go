package main

import (
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func remoteArtworkFailure() error {
	return mediaError(502, "원격 앨범 커버를 불러오지 못했습니다.")
}

func (source *remoteMedia) artwork(parent context.Context, cover string, size int) (artworkBytes, error) {
	if cover == "" {
		return artworkBytes{}, nil
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	if source.runtime != nil {
		owned, release, err := source.runtime.requestContext(ctx)
		if err != nil {
			return artworkBytes{}, err
		}
		defer release()
		ctx = owned
	}
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return artworkBytes{}, remoteArtworkFailure()
	}
	salt := hex.EncodeToString(random[:])
	token := md5.Sum([]byte(source.password + salt)) // Subsonic authentication wire contract.
	form := url.Values{"u": {source.username}, "t": {hex.EncodeToString(token[:])}, "s": {salt}, "v": {"1.16.1"}, "c": {"MusicCore"}, "f": {"json"}, "id": {cover}}
	limit := int64(32 << 20)
	if size > 0 {
		form.Set("size", strconv.Itoa(size))
		limit = 8 << 20
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, source.base+"/rest/getCoverArt.view", strings.NewReader(form.Encode()))
	if err != nil || source.client == nil {
		return artworkBytes{}, remoteArtworkFailure()
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept-Encoding", "identity")
	client := *source.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// Bound header wait without cloning/discarding the shared connection pool.
	headerTimer := time.AfterFunc(10*time.Second, cancel)
	response, err := client.Do(request)
	headerTimer.Stop()
	if err != nil {
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		if parent.Err() != nil {
			return artworkBytes{}, parent.Err()
		}
		return artworkBytes{}, remoteArtworkFailure()
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return artworkBytes{}, remoteArtworkFailure()
	}
	var reader io.Reader = response.Body
	switch strings.ToLower(strings.TrimSpace(response.Header.Get("Content-Encoding"))) {
	case "", "identity":
	case "gzip":
		compressed, err := gzip.NewReader(io.LimitReader(response.Body, limit+1))
		if err != nil {
			return artworkBytes{}, remoteArtworkFailure()
		}
		defer compressed.Close()
		reader = compressed
	default:
		return artworkBytes{}, remoteArtworkFailure()
	}
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if ctx.Err() != nil {
		if parent.Err() != nil {
			return artworkBytes{}, parent.Err()
		}
		return artworkBytes{}, remoteArtworkFailure()
	}
	if len(data) > int(limit) && size == 0 {
		return artworkBytes{}, &coreHTTPError{413, "원본 사진은 32MiB까지 지원합니다."}
	}
	if err != nil || len(data) > int(limit) {
		return artworkBytes{}, remoteArtworkFailure()
	}
	mime := artworkImageType(data)
	if mime == "" {
		return artworkBytes{}, remoteArtworkFailure()
	}
	return artworkBytes{data, mime}, nil
}
