package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/fernet/fernet-go"
	"github.com/jackc/pgx/v5"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type remoteSourcesRuntime struct {
	client *http.Client
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	closed bool
	active sync.WaitGroup
	probes chan struct{}
}

func newRemoteSourcesRuntime() *remoteSourcesRuntime {
	ctx, cancel := context.WithCancel(context.Background())
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			return &remoteIdleConn{Conn: conn}, nil
		},
		// Connection deadlines cannot isolate HTTP/2 multiplexed streams.
		TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
		MaxIdleConns: 100, IdleConnTimeout: 90 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second, ExpectContinueTimeout: time.Second,
		ResponseHeaderTimeout: 30 * time.Second, DisableCompression: true,
	}
	return &remoteSourcesRuntime{ctx: ctx, cancel: cancel, probes: make(chan struct{}, 2), client: &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type remoteIdleConn struct{ net.Conn }

func (conn *remoteIdleConn) Read(buffer []byte) (int, error) {
	if err := conn.Conn.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return 0, err
	}
	return conn.Conn.Read(buffer)
}

func (conn *remoteIdleConn) Write(buffer []byte) (int, error) {
	if err := conn.Conn.SetWriteDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return 0, err
	}
	return conn.Conn.Write(buffer)
}

// The caller retains release until headers and body have both finished. Registry
// DB reads do not acquire a request lease. The runtime only owns network work.
func (runtime *remoteSourcesRuntime) requestContext(parent context.Context) (context.Context, func(), error) {
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	if runtime.closed {
		return nil, nil, context.Canceled
	}
	if err := parent.Err(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(runtime.ctx, cancel)
	runtime.active.Add(1)
	var once sync.Once
	release := func() {
		once.Do(func() {
			stop()
			cancel()
			runtime.active.Done()
		})
	}
	return ctx, release, nil
}

func (runtime *remoteSourcesRuntime) close() {
	if runtime == nil {
		return
	}
	runtime.mu.Lock()
	runtime.closed = true
	runtime.cancel()
	runtime.mu.Unlock()
	runtime.active.Wait()
	runtime.client.CloseIdleConnections()
}

type remoteSourceRecord struct {
	library, kind, base, username, credential string
	externalID, revision                      string
	enabled                                   bool
	codec                                     json.RawMessage
}

func (s *server) readRemoteMedia(ctx context.Context, tx pgx.Tx, asset mediaAsset) (*remoteMedia, error) {
	if s.remote == nil {
		return nil, errMediaLegacy
	}
	var record remoteSourceRecord
	err := tx.QueryRow(ctx, `SELECT source.library_id,source.kind,source.url,source.username,
 source.credential,source.enabled,remote.external_id,remote.revision,a.tags::jsonb->'codec'
 FROM remote_assets remote JOIN remote_sources source ON source.library_id=remote.source_id
 JOIN file_assets a ON a.id=remote.asset_id WHERE remote.asset_id=$1`, asset.ID).
		Scan(&record.library, &record.kind, &record.base, &record.username, &record.credential,
			&record.enabled, &record.externalID, &record.revision, &record.codec)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, mediaError(409, "음악 저장소 목록을 갱신하세요.")
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, mediaError(503, "음악 저장소 연결 정보를 읽지 못했습니다.")
	}
	return resolveRemoteSource(s.remote, s.mediaSecret, asset, record)
}

func resolveRemoteSource(runtime *remoteSourcesRuntime, secret []byte, asset mediaAsset, record remoteSourceRecord) (*remoteMedia, error) {
	if asset.Status != "available" || asset.LibraryStatus == "unavailable" || asset.LibraryStatus == "not_scanned" ||
		asset.Library != record.library || asset.Revision != record.revision {
		return nil, mediaError(409, "음악 저장소 목록을 갱신하세요.")
	}
	if !record.enabled {
		return nil, mediaError(409, "이 음악 저장소의 연결이 꺼져 있습니다.")
	}
	if record.kind != "navidrome" {
		return nil, mediaError(503, "이 원격 음악 저장소 종류는 아직 지원하지 않습니다.")
	}
	password, err := remoteSourcePassword(secret, record.library, record.credential)
	if err != nil {
		return nil, err
	}
	base, err := remoteSourceURL(record.base)
	if err != nil {
		return nil, mediaError(409, "등록된 음악 저장소 주소를 확인하세요.")
	}
	size, err := strconv.ParseInt(asset.Size, 10, 64)
	if err != nil || size < 0 {
		return nil, mediaError(409, "음악 저장소 목록을 갱신하세요.")
	}
	codec := ""
	if len(record.codec) > 0 && string(record.codec) != "null" {
		if !documentJSONUnicode(record.codec) || json.Unmarshal(record.codec, &codec) != nil {
			return nil, mediaError(409, "음악 저장소 목록을 갱신하세요.")
		}
	}
	return &remoteMedia{base: base, username: record.username, password: password, externalID: record.externalID,
		revision: record.revision, codec: codec, size: size, client: runtime.client, runtime: runtime}, nil
}

func remoteSourcePassword(secret []byte, library, credential string) (string, error) {
	invalid := func() (string, error) {
		return "", mediaError(409, "저장소 비밀번호를 다시 입력하세요. Core 암호화 키가 바뀌었습니다.")
	}
	// seal permits 4096 Unicode code points; JSON surrogate pairs can occupy
	// twelve bytes each. Bound damaged DB values without rejecting that maximum.
	if len(credential) > 128*1024 || !utf8.Valid(secret) {
		return invalid()
	}
	decoded, err := remoteFernetBytes(credential)
	if err != nil || len(decoded) < 73 || decoded[0] != 0x80 || (len(decoded)-57)%16 != 0 {
		return invalid()
	}
	hash := sha256.New()
	_, _ = hash.Write([]byte("music-core:source-credentials:v1\x00"))
	_, _ = hash.Write(secret)
	var key fernet.Key
	copy(key[:], hash.Sum(nil))
	// Re-encode validated bytes because this pinned library ignores Decode's
	// error. Authentication and decryption remain entirely in the MIT library.
	plain := fernet.VerifyAndDecrypt([]byte(base64.URLEncoding.EncodeToString(decoded)), 0, []*fernet.Key{&key})
	if plain == nil {
		return invalid()
	}
	// The pinned unpad accepts pad=0 or >16. Verify the amount removed without
	// implementing AES/HMAC/padding ourselves; all cryptography ran above.
	padding := len(decoded) - 57 - len(plain)
	if padding < 1 || padding > 16 || !documentJSONUnicode(plain) {
		return invalid()
	}
	var payload []any
	if tracksDecode(plain, &payload) != nil || len(payload) != 2 {
		return invalid()
	}
	bound, libraryOK := payload[0].(string)
	password, passwordOK := payload[1].(string)
	if !libraryOK || bound != library || !passwordOK {
		return invalid()
	}
	return password, nil
}

// Python's urlsafe_b64decode accepts standard and URL alphabets and ignores
// non-alphabet bytes. Preserve canonical/whitespace forms and trailing surplus
// padding; embedded padding is rejected instead of using a partial Go decode.
func remoteFernetBytes(token string) ([]byte, error) {
	var alphabet strings.Builder
	padding, ended := 0, false
	for i := 0; i < len(token); i++ {
		ch := token[i]
		if ch == '=' {
			padding++
			ended = true
			continue
		}
		if ch == '-' {
			ch = '+'
		} else if ch == '_' {
			ch = '/'
		}
		if ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '+' || ch == '/' {
			if ended {
				return nil, errors.New("invalid credential encoding")
			}
			alphabet.WriteByte(ch)
		}
	}
	text := alphabet.String()
	if len(text)%4 == 1 || (4-len(text)%4)%4 > padding {
		return nil, errors.New("invalid credential encoding")
	}
	return base64.RawStdEncoding.DecodeString(text)
}

func remoteSourceURL(value string) (string, error) {
	invalid := errors.New("invalid source URL")
	if !utf8.ValidString(value) || strings.ContainsRune(value, '\\') {
		return "", invalid
	}
	for _, ch := range value {
		if ch < 32 {
			return "", invalid
		}
	}
	value = documentStrip(value)
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" {
		return "", invalid
	}
	host := parsed.Hostname()
	if address, zone, found := strings.Cut(host, "%"); found {
		host = strings.ToLower(address) + "%25" + cases.Lower(language.Und).String(zone)
	} else {
		host = cases.Lower(language.Und).String(host)
	}
	if strings.ContainsRune(host, ':') {
		host = "[" + host + "]"
	}
	if portText := parsed.Port(); portText != "" {
		port, err := strconv.ParseUint(portText, 10, 16)
		if err != nil {
			return "", invalid
		}
		if port != 0 && !(parsed.Scheme == "http" && port == 80) && !(parsed.Scheme == "https" && port == 443) {
			host += ":" + strconv.FormatUint(port, 10)
		}
	}
	// Preserve path spelling and Unicode, including escaped slashes, exactly as
	// source_url does. URL.String/EscapedPath would rewrite some accepted paths.
	separator := strings.Index(value, "://")
	if separator < 0 {
		return "", invalid
	}
	path := ""
	authority := value[separator+3:]
	if index := strings.IndexAny(authority, "/?#"); index >= 0 && authority[index] == '/' {
		path = authority[index:]
		if end := strings.IndexAny(path, "?#"); end >= 0 {
			path = path[:end]
		}
	}
	return parsed.Scheme + "://" + host + strings.TrimRight(path, "/"), nil
}
