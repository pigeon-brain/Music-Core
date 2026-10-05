package main

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// This value exists only for the requested track. Never serialize or log it.
type remoteMedia struct {
	base, username, password, externalID, revision, codec string
	size                                                  int64
	client                                                *http.Client
	runtime                                               *remoteSourcesRuntime
}

const remoteMediaMaxBytes int64 = 16 << 30

var (
	remoteRequestedRange = regexp.MustCompile(`^bytes=(?:[0-9]+-[0-9]*|-[0-9]+)$`)
	remoteReturnedRange  = regexp.MustCompile(`^bytes ([0-9]+)-([0-9]+)/([0-9]+)$`)
	remoteDigits         = regexp.MustCompile(`^[0-9]+$`)
	errRemoteMediaBody   = errors.New("remote original body failed")
)

func remoteMediaRange(value string) error {
	if value != "" && (len(value) > 100 || !remoteRequestedRange.MatchString(value)) {
		return mediaError(416, "단일 바이트 범위만 요청할 수 있습니다.")
	}
	return nil
}

func remoteInteger(value string) *big.Int {
	n, _ := new(big.Int).SetString(value, 10)
	return n
}

// Validate before forwarding any header. Unknown body length is represented by
// -1; request Range and upstream 200 deliberately retain the existing contract.
func (source *remoteMedia) validate(response *http.Response, requestedRange string) (int64, error) {
	if response.StatusCode == 416 {
		return 0, mediaError(416, "원본의 요청 범위를 벗어났습니다.")
	}
	if response.StatusCode != 200 && response.StatusCode != 206 {
		return 0, mediaError(502, "원격 음악 서버가 원본을 보내지 못했습니다. 연결과 계정 권한을 확인하세요.")
	}
	mime := strings.ToLower(strings.SplitN(response.Header.Get("Content-Type"), ";", 2)[0])
	if !strings.HasPrefix(mime, "audio/") && mime != "application/octet-stream" && mime != "application/ogg" {
		return 0, mediaError(502, "원격 서버가 음원 대신 오류 응답을 보냈습니다.")
	}
	encoding, exists := response.Header["Content-Encoding"]
	if exists && (len(encoding) != 1 || encoding[0] != "identity") {
		return 0, mediaError(502, "원본 스트림의 전송 인코딩이 예상과 다릅니다.")
	}
	expected := int64(-1)
	length, present := response.Header["Content-Length"]
	if present {
		if len(length) != 1 || !remoteDigits.MatchString(length[0]) {
			return 0, mediaError(502, "원격 음원 크기 응답이 올바르지 않습니다.")
		}
		n := remoteInteger(length[0])
		if n.Cmp(big.NewInt(remoteMediaMaxBytes)) > 0 {
			return 0, mediaError(502, "원격 음원 크기 응답이 올바르지 않습니다.")
		}
		expected = n.Int64()
	}
	if response.StatusCode == 206 {
		bounds := remoteReturnedRange.FindStringSubmatch(response.Header.Get("Content-Range"))
		if requestedRange == "" || bounds == nil {
			return 0, mediaError(502, "원격 서버의 부분 전송 응답이 올바르지 않습니다.")
		}
		start, end, total := remoteInteger(bounds[1]), remoteInteger(bounds[2]), remoteInteger(bounds[3])
		count := new(big.Int).Add(new(big.Int).Sub(end, start), big.NewInt(1))
		if end.Cmp(start) < 0 || end.Cmp(total) >= 0 || source.size != 0 && total.Cmp(big.NewInt(source.size)) != 0 || present && count.Cmp(big.NewInt(expected)) != 0 {
			return 0, mediaError(409, "원격 원본 크기가 바뀌었습니다. 저장소 목록을 갱신하세요.")
		}
		if remoteMediaRange(requestedRange) != nil {
			return 0, mediaError(502, "원격 서버의 부분 전송 응답이 올바르지 않습니다.")
		}
		lo, hi, _ := strings.Cut(strings.TrimPrefix(requestedRange, "bytes="), "-")
		expectedStart := new(big.Int)
		if lo != "" {
			expectedStart = remoteInteger(lo)
		} else {
			expectedStart.Sub(total, remoteInteger(hi))
			if expectedStart.Sign() < 0 {
				expectedStart.SetInt64(0)
			}
		}
		expectedEnd := new(big.Int).Sub(total, big.NewInt(1))
		if lo != "" && hi != "" && remoteInteger(hi).Cmp(expectedEnd) < 0 {
			expectedEnd = remoteInteger(hi)
		}
		if start.Cmp(expectedStart) != 0 || end.Cmp(expectedEnd) != 0 {
			return 0, mediaError(502, "원격 서버가 다른 바이트 범위를 반환했습니다.")
		}
		if !present {
			// The body limit still applies when a dishonest source claims a huge total.
			if count.Cmp(big.NewInt(remoteMediaMaxBytes)) > 0 {
				return 0, mediaError(502, "원격 음원 크기 응답이 올바르지 않습니다.")
			}
			expected = count.Int64()
		}
	} else {
		if source.size != 0 && present && expected != source.size {
			return 0, mediaError(409, "원격 원본 크기가 바뀌었습니다. 저장소 목록을 갱신하세요.")
		}
		if !present && source.size != 0 {
			expected = source.size
		}
	}
	return expected, nil
}

// The configured client has per-I/O timeouts, not a total 30s download timeout.
// Both GET and HEAD clients use the provider's POST original-byte API.
func (source *remoteMedia) open(parent context.Context, requestedRange string) (*http.Response, func(), error) {
	if err := remoteMediaRange(requestedRange); err != nil {
		return nil, nil, err
	}
	ctx, release := context.WithCancel(parent)
	if source.runtime != nil {
		release()
		var err error
		ctx, release, err = source.runtime.requestContext(parent)
		if err != nil {
			return nil, nil, err
		}
	}
	failed := func(err error) (*http.Response, func(), error) { release(); return nil, nil, err }
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return failed(mediaError(502, "원격 음악 서버와 통신하지 못했습니다."))
	}
	salt := hex.EncodeToString(random[:])
	token := md5.Sum([]byte(source.password + salt)) // Existing Subsonic wire protocol.
	form := url.Values{"u": {source.username}, "t": {hex.EncodeToString(token[:])}, "s": {salt}, "v": {"1.16.1"}, "c": {"MusicCore"}, "f": {"json"}, "id": {source.externalID}, "format": {"raw"}}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, source.base+"/rest/stream.view", strings.NewReader(form.Encode()))
	if err != nil || source.client == nil {
		return failed(mediaError(502, "원격 음악 서버와 통신하지 못했습니다."))
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept-Encoding", "identity")
	if requestedRange != "" {
		r.Header.Set("Range", requestedRange)
	}
	client := *source.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(r)
	if err != nil {
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		if parent.Err() != nil {
			return failed(parent.Err())
		}
		return failed(mediaError(502, "원격 음악 서버와 통신하지 못했습니다."))
	}
	return response, func() { response.Body.Close(); release() }, nil
}

func remoteMediaCopy(ctx context.Context, writer io.Writer, reader io.Reader, expected int64) error {
	limit := remoteMediaMaxBytes
	if expected >= 0 {
		limit = min(limit, expected)
	}
	buffer := make([]byte, 64<<10)
	received := int64(0)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := reader.Read(buffer)
		if n > 0 {
			if int64(n) > limit-received {
				return errRemoteMediaBody
			}
			received += int64(n)
			written, writeErr := writer.Write(buffer[:n])
			if writeErr != nil || written != n {
				return errRemoteMediaBody
			}
		}
		if err == io.EOF {
			if expected >= 0 && received != expected {
				return errRemoteMediaBody
			}
			return nil
		}
		if err != nil {
			return errRemoteMediaBody
		}
	}
}

func (source *remoteMedia) serve(w http.ResponseWriter, r *http.Request) error {
	response, close, err := source.open(r.Context(), r.Header.Get("Range"))
	if err != nil {
		return err
	}
	defer close()
	expected, err := source.validate(response, r.Header.Get("Range"))
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	for _, key := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if value, present := response.Header[key]; present {
			w.Header()[key] = append([]string(nil), value...)
		}
	}
	w.WriteHeader(response.StatusCode)
	if r.Method == http.MethodHead {
		return nil
	}
	return remoteMediaCopy(r.Context(), w, response.Body, expected)
}

// Close the FFmpeg input on every exit, including a provider validation error.
func (source *remoteMedia) feed(ctx context.Context, writer io.WriteCloser) error {
	defer writer.Close()
	response, close, err := source.open(ctx, "")
	if err != nil {
		return err
	}
	defer close()
	expected, err := source.validate(response, "")
	if err != nil {
		return err
	}
	return remoteMediaCopy(ctx, writer, response.Body, expected)
}
