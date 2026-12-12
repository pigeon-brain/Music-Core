package main

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

const sourceRegistryResponseLimit = 8 << 20

func sourceRegistryFailure(kind string) error {
	code := scanInvalidFormat
	switch kind {
	case "ReadTimeout", "ConnectTimeout":
		code = scanTimeout
	case "ConnectError", "ReadError":
		code = scanConnection
	case "HTTPStatusError":
		code = scanInternal
	}
	return scanCategorize(code, &coreHTTPError{400, "Navidrome 연결 실패 (" + kind + ")"})
}

// Only read-only registry, scan and source-playlist requests use this path. Credentials stay
// in the POST body; errors never contain an upstream URL, body, or error text.
func sourceRegistryCall(parent context.Context, runtime *remoteSourcesRuntime, base, username, password, method string, parameters url.Values) (map[string]any, error) {
	return sourceRegistryRead(parent, runtime, base, username, password, method, parameters, 15*time.Second)
}

// Scans already have a complete-list deadline. Do not replace it with a 15s
// per-page cap; a slow but progressing page must keep the original contract.
func sourceRegistryRead(parent context.Context, runtime *remoteSourcesRuntime, base, username, password, method string, parameters url.Values, budget time.Duration) (map[string]any, error) {
	if method != "ping" && method != "search3" && method != "getPlaylists" && method != "getPlaylist" {
		return nil, &coreHTTPError{400, "저장소 확인 요청 형식이 올바르지 않습니다."}
	}
	if runtime == nil || runtime.client == nil {
		return nil, errors.New("source registry runtime unavailable")
	}
	owned, release, err := runtime.requestContext(parent)
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, cancel := context.WithCancel(owned)
	if budget > 0 {
		cancel()
		ctx, cancel = context.WithTimeout(owned, budget)
	}
	defer cancel()
	// Bound large compressed/decoded probe bodies across sources. Queued probes
	// own no DB lease or body buffer and participate in runtime cancellation.
	select {
	case runtime.probes <- struct{}{}:
		defer func() { <-runtime.probes }()
	case <-ctx.Done():
		if parent.Err() != nil {
			return nil, parent.Err()
		}
		if owned.Err() != nil {
			return nil, owned.Err()
		}
		return nil, scanCategorize(scanTimeout, &coreHTTPError{400, "추천 요청 대기 시간이 끝났습니다."})
	}
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, errors.New("source registry entropy unavailable")
	}
	salt := hex.EncodeToString(random[:])
	token := md5.Sum([]byte(password + salt)) // Existing Subsonic authentication.
	form := url.Values{"u": {username}, "t": {hex.EncodeToString(token[:])}, "s": {salt}, "v": {"1.16.1"}, "c": {"MusicCore"}, "f": {"json"}}
	for key, values := range parameters {
		if _, reserved := form[key]; reserved {
			return nil, &coreHTTPError{400, "저장소 확인 요청 형식이 올바르지 않습니다."}
		}
		form[key] = append([]string(nil), values...)
	}
	u, parseErr := url.Parse(base)
	if parseErr != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(base, "#") || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, sourceRegistryFailure("InvalidURL")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/rest/"+method+".view", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, sourceRegistryFailure("InvalidURL")
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept-Encoding", "gzip, deflate")
	client := *runtime.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var idleExpired atomic.Bool
	timer := time.AfterFunc(5*time.Second, func() { idleExpired.Store(true); cancel() })
	response, err := client.Do(r)
	timer.Stop()
	failure := func(kind string) error {
		if parent.Err() != nil {
			return parent.Err()
		}
		if owned.Err() != nil {
			return owned.Err()
		}
		if idleExpired.Load() {
			return sourceRegistryFailure("ReadTimeout")
		}
		if ctx.Err() != nil {
			return scanCategorize(scanTimeout, &coreHTTPError{400, "추천 요청 대기 시간이 끝났습니다."})
		}
		return sourceRegistryFailure(kind)
	}
	if err != nil {
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, failure("ConnectTimeout")
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(err.Error(), "malformed HTTP") {
			return nil, failure("RemoteProtocolError")
		}
		return nil, failure("ConnectError")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		err := failure("HTTPStatusError")
		if scanFailureCodeOf(err) == scanInternal {
			switch response.StatusCode {
			case http.StatusUnauthorized:
				err = scanCategorize(scanAuthentication, err)
			case http.StatusForbidden:
				err = scanCategorize(scanPermission, err)
			case http.StatusRequestTimeout, http.StatusGatewayTimeout:
				err = scanCategorize(scanTimeout, err)
			case http.StatusBadGateway, http.StatusServiceUnavailable:
				err = scanCategorize(scanConnection, err)
			}
		}
		return nil, err
	}
	// Runtime's shared download transport uses longer timeouts. Each probe owns
	// its cancellation timer, including blocked reads on a reused connection.
	compressed := &sourceRegistryReader{reader: response.Body, cancel: cancel, expired: &idleExpired}
	limited := &sourceRegistryLimitReader{reader: compressed, remaining: sourceRegistryResponseLimit}
	var reader io.Reader = limited
	var decoder io.ReadCloser
	switch strings.ToLower(strings.TrimSpace(response.Header.Get("Content-Encoding"))) {
	case "", "identity":
	case "gzip":
		decoder, err = gzip.NewReader(limited)
	case "deflate":
		// HTTPX accepts both zlib-wrapped and raw RFC 1951 deflate streams.
		buffered := bufio.NewReader(limited)
		var header []byte
		header, err = buffered.Peek(2)
		if err == nil {
			if header[0]&15 == 8 && (int(header[0])*256+int(header[1]))%31 == 0 {
				decoder, err = zlib.NewReader(buffered)
			} else {
				decoder = flate.NewReader(buffered)
			}
		}
	default:
		return nil, failure("DecodingError")
	}
	if err != nil {
		if errors.Is(err, errSourceRegistrySize) {
			return nil, scanCategorize(scanInvalidFormat, &coreHTTPError{400, "추천 응답 크기 한도를 초과했습니다."})
		}
		return nil, failure(sourceRegistryReadFailure(err, "DecodingError"))
	}
	if decoder != nil {
		defer decoder.Close()
		reader = decoder
	}
	raw, err := io.ReadAll(io.LimitReader(reader, sourceRegistryResponseLimit+1))
	if parent.Err() != nil || owned.Err() != nil || ctx.Err() != nil {
		return nil, failure("ReadError")
	}
	if errors.Is(err, errSourceRegistrySize) || len(raw) > sourceRegistryResponseLimit {
		return nil, scanCategorize(scanInvalidFormat, &coreHTTPError{400, "추천 응답 크기 한도를 초과했습니다."})
	}
	if err != nil {
		if decoder != nil {
			return nil, failure(sourceRegistryReadFailure(err, "DecodingError"))
		}
		return nil, failure(sourceRegistryReadFailure(err, "RemoteProtocolError"))
	}
	return sourceRegistryDecode(raw)
}

func sourceRegistryReadFailure(err error, fallback string) string {
	var network net.Error
	var operation *net.OpError
	switch {
	case errors.As(err, &network) && network.Timeout():
		return "ReadTimeout"
	case errors.As(err, &operation), errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.ECONNABORTED),
		errors.Is(err, net.ErrClosed):
		return "ReadError"
	default:
		return fallback
	}
}

type sourceRegistryReader struct {
	reader  io.Reader
	cancel  context.CancelFunc
	expired *atomic.Bool
}

func (reader *sourceRegistryReader) Read(buffer []byte) (int, error) {
	timer := time.AfterFunc(5*time.Second, func() { reader.expired.Store(true); reader.cancel() })
	n, err := reader.reader.Read(buffer)
	timer.Stop()
	return n, err
}

var errSourceRegistrySize = errors.New("source registry response limit")

type sourceRegistryLimitReader struct {
	reader    io.Reader
	remaining int
}

func (reader *sourceRegistryLimitReader) Read(buffer []byte) (int, error) {
	if len(buffer) > reader.remaining+1 {
		buffer = buffer[:reader.remaining+1]
	}
	n, err := reader.reader.Read(buffer)
	if n > reader.remaining {
		return 0, errSourceRegistrySize
	}
	reader.remaining -= n
	return n, err
}

// json.loads(bytes) detects UTF-8/16/32. Keep that wire contract before reusing
// tracksDecode's single-value decoder and lossless json.Number handling.
func sourceRegistryJSONBytes(raw []byte) ([]byte, error) {
	width, little, start := 1, false, 0
	switch {
	case bytes.HasPrefix(raw, []byte{0xff, 0xfe, 0, 0}):
		width, little, start = 4, true, 4
	case bytes.HasPrefix(raw, []byte{0, 0, 0xfe, 0xff}):
		width, start = 4, 4
	case bytes.HasPrefix(raw, []byte{0xff, 0xfe}):
		width, little, start = 2, true, 2
	case bytes.HasPrefix(raw, []byte{0xfe, 0xff}):
		width, start = 2, 2
	case bytes.HasPrefix(raw, []byte{0xef, 0xbb, 0xbf}):
		start = 3
	case len(raw) >= 4 && raw[0] == 0 && raw[1] == 0 && raw[2] == 0:
		width = 4
	case len(raw) >= 4 && raw[1] == 0 && raw[2] == 0 && raw[3] == 0:
		width, little = 4, true
	case len(raw) >= 2 && raw[0] == 0:
		width = 2
	case len(raw) >= 2 && raw[1] == 0:
		width, little = 2, true
	}
	raw = raw[start:]
	if width == 1 {
		if !utf8.Valid(raw) {
			return nil, sourceRegistryFailure("UnicodeDecodeError")
		}
		return raw, nil
	}
	if len(raw)%width != 0 {
		return nil, sourceRegistryFailure("UnicodeDecodeError")
	}
	var order binary.ByteOrder = binary.BigEndian
	if little {
		order = binary.LittleEndian
	}
	var out strings.Builder
	for i := 0; i < len(raw); i += width {
		var r rune
		if width == 4 {
			r = rune(order.Uint32(raw[i : i+4]))
		} else {
			r = rune(order.Uint16(raw[i : i+2]))
		}
		if width == 2 && r >= 0xd800 && r <= 0xdbff && i+2 < len(raw) {
			low := rune(order.Uint16(raw[i+2 : i+4]))
			if low >= 0xdc00 && low <= 0xdfff {
				r = utf16.DecodeRune(r, low)
				i += 2
			}
		}
		if r >= 0xd800 && r <= 0xdfff {
			return nil, scanCategorize(scanInvalidFormat, &coreHTTPError{400, "Navidrome 응답의 Unicode 형식을 지원하지 않습니다."})
		}
		if r < 0 || r > utf8.MaxRune {
			return nil, sourceRegistryFailure("UnicodeDecodeError")
		}
		out.WriteRune(r)
	}
	return []byte(out.String()), nil
}

var sourceRegistrySafeCode = regexp.MustCompile(`^[0-9]{1,3}$`)

func sourceRegistryDecode(raw []byte) (map[string]any, error) {
	raw, err := sourceRegistryJSONBytes(raw)
	if err != nil {
		return nil, err
	}
	var value any
	if tracksDecode(raw, &value) != nil {
		return nil, sourceRegistryFailure("JSONDecodeError")
	}
	if !documentJSONUnicode(raw) {
		return nil, scanCategorize(scanInvalidFormat, &coreHTTPError{400, "Navidrome 응답의 Unicode 형식을 지원하지 않습니다."})
	}
	envelope, ok := value.(map[string]any)
	if !ok {
		return nil, sourceRegistryFailure("TypeError")
	}
	rawRoot, exists := envelope["subsonic-response"]
	if !exists {
		return nil, sourceRegistryFailure("KeyError")
	}
	root, ok := rawRoot.(map[string]any)
	if !ok {
		return nil, scanCategorize(scanInvalidFormat, &coreHTTPError{400, "Navidrome 응답 형식이 올바르지 않습니다."})
	}
	if root["status"] != "ok" {
		code := "unknown"
		if value, exists := root["error"]; exists {
			failure, ok := value.(map[string]any)
			if !ok {
				return nil, scanCategorize(scanInvalidFormat, &coreHTTPError{500, "Internal Server Error"})
			}
			if number, ok := failure["code"].(json.Number); ok && sourceRegistrySafeCode.MatchString(string(number)) {
				code = string(number)
			}
		}
		category := scanInternal
		switch code {
		case "40", "41":
			category = scanAuthentication
		case "50":
			category = scanPermission
		case "10", "20", "30", "unknown":
			category = scanInvalidFormat
		}
		return nil, scanCategorize(category, &coreHTTPError{400, "Navidrome API 오류 (" + code + ")"})
	}
	return root, nil
}
