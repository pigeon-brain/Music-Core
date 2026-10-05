package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type mediaClaims struct {
	Asset    string          `json:"asset"`
	Auth     string          `json:"auth"`
	Expires  float64         `json:"expires"`
	Playback map[string]any  `json:"playback,omitempty"`
	Revision json.RawMessage `json:"revision,omitempty"`
	Stream   json.RawMessage `json:"stream,omitempty"`
}

type mediaAsset struct {
	ID, Library, Relative, Size, Mtime, Revision, Status string
	Root, Identity, LibraryStatus                        string
	Remote                                               bool
}

type mediaFailure struct {
	status  int
	message string
}

func (e *mediaFailure) Error() string             { return e.message }
func mediaError(status int, message string) error { return &mediaFailure{status, message} }

func (s *server) encodeMediaTicket(claims mediaClaims) (string, error) {
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, s.mediaSecret)
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil)), nil
}

func (s *server) decodeMediaTicket(ticket, assetID string, now float64) (mediaClaims, error) {
	claims := mediaClaims{}
	invalid := mediaError(401, "재생 링크가 만료됐습니다. 곡을 다시 선택하세요.")
	if len(ticket) > 2048 {
		return claims, invalid
	}
	payload, signature, ok := strings.Cut(ticket, ".")
	if !ok || strings.Contains(signature, ".") {
		return claims, invalid
	}
	mac := hmac.New(sha256.New, s.mediaSecret)
	mac.Write([]byte(payload))
	// Python's signature is lowercase hexadecimal; preserve that wire contract.
	if !hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(signature)) {
		return claims, invalid
	}
	body, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(payload, "="))
	if err != nil || json.Unmarshal(body, &claims) != nil || claims.Asset != assetID || claims.Auth == "" || claims.Expires <= now {
		return claims, invalid
	}
	return claims, nil
}

func readMediaAsset(ctx context.Context, tx pgx.Tx, id string) (mediaAsset, error) {
	a := mediaAsset{ID: id}
	err := tx.QueryRow(ctx, `SELECT a.library_id,a.relative_path,a.size,a.mtime_ns,
	 COALESCE(remote.revision,a.content_hash,''),a.status,l.root,l.root_identity,l.status,
	 remote.asset_id IS NOT NULL FROM file_assets a JOIN libraries l ON l.id=a.library_id
	 LEFT JOIN remote_assets remote ON remote.asset_id=a.id WHERE a.id=$1`, id).
		Scan(&a.Library, &a.Relative, &a.Size, &a.Mtime, &a.Revision, &a.Status, &a.Root, &a.Identity, &a.LibraryStatus, &a.Remote)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, mediaError(404, "곡을 찾을 수 없습니다.")
	}
	return a, err
}

func hasLibrary(ids []string, id string) bool {
	for _, candidate := range ids {
		if candidate == id {
			return true
		}
	}
	return false
}

func (s *server) authorizeMediaTicket(ctx context.Context, tx pgx.Tx, a mediaAsset, claims mediaClaims) error {
	if !hmac.Equal([]byte(claims.Auth), []byte(hex.EncodeToString(s.adminDigest[:]))) {
		var raw []byte
		err := tx.QueryRow(ctx, `SELECT library_ids FROM api_tokens WHERE digest=$1 AND revoked=false`, claims.Auth).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return mediaError(403, "이 재생 링크의 접근 권한이 없습니다.")
		}
		if err != nil {
			return err
		}
		var ids []string
		if err = json.Unmarshal(raw, &ids); err != nil {
			return err
		}
		if !hasLibrary(ids, a.Library) {
			return mediaError(403, "이 재생 링크의 접근 권한이 없습니다.")
		}
	}
	if claims.Playback != nil {
		if err := validateMediaBinding(ctx, tx, a.ID, claims.Playback, float64(time.Now().UnixNano())/1e9); err != nil {
			return err
		}
	}
	return nil
}

func validateMediaBinding(ctx context.Context, tx pgx.Tx, asset string, binding map[string]any, now float64) error {
	invalid := mediaError(409, "재생 출력이나 현재 곡이 변경됐습니다.")
	session, ok := binding["session"].(string)
	if !ok {
		return invalid
	}
	var queueRaw []byte
	var current, leaseDigest *string
	var leaseUntil *float64
	var playback, desired string
	var generation, version, transport int64
	err := tx.QueryRow(ctx, `SELECT queue,current_entry_id,playback_id,desired_state,
	 output_generation,lease_digest,lease_until,version,transport_revision FROM playback_sessions WHERE id=$1`, session).
		Scan(&queueRaw, &current, &playback, &desired, &generation, &leaseDigest, &leaseUntil, &version, &transport)
	if errors.Is(err, pgx.ErrNoRows) {
		return invalid
	}
	if err != nil {
		return err
	}
	if leaseDigest == nil || *leaseDigest == "" || leaseUntil == nil || *leaseUntil <= now || binding["generation"] != float64(generation) {
		return invalid
	}
	var queue []struct {
		ID    string `json:"id"`
		Asset string `json:"asset_id"`
	}
	if err = json.Unmarshal(queueRaw, &queue); err != nil {
		return err
	}
	active, pendingEntry := false, false
	for _, entry := range queue {
		if current != nil && entry.ID == *current && entry.Asset == asset && binding["playback"] == playback {
			active = true
		}
		if entry.ID == binding["entry"] && entry.Asset == asset {
			pendingEntry = true
		}
	}
	exp, _ := binding["exp"].(float64)
	pending := desired == "playing" && exp > now && binding["v"] == float64(version) &&
		binding["t"] == float64(transport) && binding["from"] == playback && pendingEntry
	if !active && !pending {
		return invalid
	}
	return nil
}

func mediaRoute(r *http.Request) (id, kind string) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) == 3 && parts[0] == "api" && parts[1] == "media" && parts[2] != "" && (r.Method == "GET" || r.Method == "HEAD") {
		return parts[2], "ticket-stream"
	}
	if len(parts) == 4 && parts[0] == "api" && parts[1] == "assets" && parts[2] != "" {
		if parts[3] == "stream" && (r.Method == "GET" || r.Method == "HEAD") {
			return parts[2], "stream"
		}
		if parts[3] == "playback-ticket" && r.Method == "POST" {
			return parts[2], "issue"
		}
	}
	return "", ""
}

// Validate and open inside a short transaction; release the pool connection
// before streaming. Each new Range request rechecks revocation and output lease.
type mediaInput struct {
	file   *os.File
	remote *remoteMedia
}

func (s *server) openMedia(r *http.Request, id, kind string) (*mediaInput, mediaClaims, error) {
	claims := mediaClaims{}
	var err error
	if kind == "ticket-stream" {
		claims, err = s.decodeMediaTicket(r.URL.Query().Get("ticket"), id, float64(time.Now().UnixNano())/1e9)
		if err != nil {
			return nil, claims, err
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, claims, err
	}
	defer tx.Rollback(ctx)
	var actor principal
	if kind != "ticket-stream" {
		actor, err = s.authenticate(ctx, tx, r.Header.Get("Authorization"))
		if errors.Is(err, errUnauthorized) {
			err = mediaError(401, "토큰이 유효하지 않거나 폐기됐습니다.")
		}
		if err != nil {
			return nil, claims, err
		}
	}
	a, err := readMediaAsset(ctx, tx, id)
	if err != nil {
		return nil, claims, err
	}
	if kind == "ticket-stream" {
		err = s.authorizeMediaTicket(ctx, tx, a, claims)
	} else if !hasLibrary(actor.Libraries, a.Library) {
		err = mediaError(404, "곡을 찾을 수 없습니다.")
	}
	if err != nil {
		return nil, claims, err
	}
	// Never silently serve raw bytes for a transformed/DSP ticket.
	transformed := len(claims.Stream) > 0 && string(claims.Stream) != "null" && string(claims.Stream) != "{}"
	if transformed && (s.playback == nil || s.playback.transcode == nil) {
		return nil, claims, errMediaLegacy
	}
	if a.Remote {
		source, err := s.readRemoteMedia(ctx, tx, a)
		if err != nil {
			return nil, claims, err
		}
		if len(claims.Revision) > 0 {
			var revision string
			if json.Unmarshal(claims.Revision, &revision) != nil || revision != source.revision {
				return nil, claims, mediaError(409, "원본 버전이 바뀌었습니다. 스캔 후 곡을 다시 선택하세요.")
			}
		}
		if kind == "issue" {
			claims = mediaClaims{Asset: id, Auth: actor.Digest, Expires: float64(time.Now().Unix() + 21600)}
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, claims, err
		}
		return &mediaInput{remote: source}, claims, nil
	}
	if a.Status != "available" || a.LibraryStatus == "unavailable" || a.LibraryStatus == "not_scanned" {
		return nil, claims, mediaError(409, "음악 파일 연결을 확인하세요.")
	}
	if len(claims.Revision) > 0 {
		var revision string
		if json.Unmarshal(claims.Revision, &revision) != nil || revision != a.Revision {
			return nil, claims, mediaError(409, "원본 버전이 바뀌었습니다. 스캔 후 곡을 다시 선택하세요.")
		}
	}
	file, err := openOriginal(a.Root, a.Identity, a.Relative, a.Size, a.Mtime)
	if errors.Is(err, errOriginalUnsupported) {
		return nil, claims, errMediaLegacy
	}
	if errors.Is(err, errOriginalChanged) {
		return nil, claims, mediaError(409, "원본이 변경됐습니다. 스캔 후 다운로드를 갱신하세요.")
	}
	if errors.Is(err, errOriginalUnavailable) {
		return nil, claims, mediaError(409, "원본 폴더 또는 파일에 접근할 수 없습니다. 다시 스캔하세요.")
	}
	if err != nil {
		return nil, claims, err
	}
	if kind == "issue" {
		claims = mediaClaims{Asset: id, Auth: actor.Digest, Expires: float64(time.Now().Unix() + 21600)}
	}
	if err = tx.Commit(ctx); err != nil {
		file.Close()
		return nil, claims, err
	}
	return &mediaInput{file: file}, claims, nil
}

var errMediaLegacy = errors.New("media adapter is not migrated")

func (s *server) serveMedia(w http.ResponseWriter, r *http.Request) bool {
	id, kind := mediaRoute(r)
	if kind == "" {
		return false
	}
	if kind == "ticket-stream" && !r.URL.Query().Has("ticket") {
		if s.playback != nil {
			detail(w, 422, "재생 티켓을 입력하세요.")
			return true
		}
		return false
	} // Existing 422 validation.
	input, claims, err := s.openMedia(r, id, kind)
	if errors.Is(err, errMediaLegacy) {
		if s.playback != nil {
			detail(w, 503, "이 음악 소스의 Go 전송 연결을 준비 중입니다.")
			return true
		}
		s.proxy.ServeHTTP(w, r)
		return true
	}
	if err != nil {
		var failure *mediaFailure
		if errors.As(err, &failure) {
			detail(w, failure.status, failure.message)
		} else {
			detail(w, 503, "원본 재생 요청을 처리할 수 없습니다.")
		}
		return true
	}
	if input.file != nil {
		defer input.file.Close()
	}
	w.Header().Set("X-Music-Core-Media", "go-postgresql")
	if kind == "issue" {
		ticket, err := s.encodeMediaTicket(claims)
		if err != nil {
			detail(w, 503, "재생 링크를 만들 수 없습니다.")
			return true
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(map[string]any{"url": "/api/media/" + id + "?ticket=" + ticket, "expires_in": 21600, "transport": "browser-original", "dsp": false})
	} else if len(claims.Stream) > 0 && string(claims.Stream) != "null" && string(claims.Stream) != "{}" {
		var stream map[string]any
		if tracksDecode(claims.Stream, &stream) != nil || len(stream) != 2 {
			detail(w, 422, "변환 전송 설정이 올바르지 않습니다.")
			return true
		}
		profile, ok := stream["profile"].(map[string]any)
		start, number := stream["start"].(json.Number)
		if !ok || !number {
			detail(w, 422, "변환 전송 설정이 올바르지 않습니다.")
			return true
		}
		position, err := start.Float64()
		if err != nil {
			detail(w, 422, "변환 전송 위치가 올바르지 않습니다.")
			return true
		}
		var revision string
		if len(claims.Revision) == 0 || string(claims.Revision) == `""` {
			// A legacy unhashed source must not share another file's None cache
			// key. Encode afresh until scanning supplies its stable content hash.
			identity, identityErr := documentID()
			if identityErr != nil {
				detail(w, 503, "변환 원본 버전을 만들 수 없습니다.")
				return true
			}
			revision = "unhashed:" + identity
		} else if json.Unmarshal(claims.Revision, &revision) != nil {
			detail(w, 422, "변환 원본 버전이 올바르지 않습니다.")
			return true
		}
		if input.remote != nil {
			err = s.playback.transcode.serveRemote(w, r, input.remote, revision, profile, position)
		} else {
			err = s.playback.transcode.serve(w, r, input.file, revision, profile, position)
		}
		if err != nil {
			writeCoreFailure(w, r, err, "변환 전송을 처리할 수 없습니다.")
		}
	} else {
		if input.remote != nil {
			if err := input.remote.serve(w, r); err != nil {
				var failure *mediaFailure
				if errors.As(err, &failure) {
					detail(w, failure.status, failure.message)
				} else {
					// Headers may already be sent. Abort; do not append a JSON error
					// to an audio body or mark a truncated stream as a complete one.
					panic(http.ErrAbortHandler)
				}
			}
		} else {
			serveOriginal(w, r, input.file)
		}
	}
	return true
}
