package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type coreHTTPError struct {
	Status  int
	Message string
}

func (e *coreHTTPError) Error() string { return e.Message }

// Pilot requests still reach the original validator with every byte intact.
// Native routes must distinguish a rejected request from an unported API. Match
// FastAPI's dependency order: malformed JSON fails before auth; model and query
// validation follow auth (including the admin dependency for token creation).
// Do not echo rejected bodies, credentials or database details in responses.
func (s *server) rejectCoreValidation(w http.ResponseWriter, r *http.Request, raw []byte, admin bool) bool {
	return s.rejectCoreValidationLimit(w, r, raw, admin, 1<<20)
}

func (s *server) rejectCoreValidationLimit(w http.ResponseWriter, r *http.Request, raw []byte, admin bool, limit int) bool {
	if s.upstream != nil {
		return false
	}
	return s.rejectParsedCoreValidation(w, r, raw, admin, limit)
}

// The source registry already owns parsed-model failures in pilot mode too.
// Keep that ownership while sharing native syntax/auth and privacy semantics.
func (s *server) rejectParsedCoreValidation(w http.ResponseWriter, r *http.Request, raw []byte, admin bool, limit int, modelDetail ...string) bool {
	if len(raw) > limit {
		detail(w, http.StatusRequestEntityTooLarge, "요청 본문이 너무 큽니다.")
		return true
	}
	if !utf8.Valid(raw) {
		detail(w, http.StatusBadRequest, "요청 본문의 문자 인코딩이 올바르지 않습니다.")
		return true
	}
	if len(raw) > 0 && !coreJSONSyntaxValid(raw) {
		detail(w, http.StatusUnprocessableEntity, "JSON 요청 본문이 올바르지 않습니다.")
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if s.pool == nil {
		detail(w, http.StatusServiceUnavailable, "요청 권한을 확인할 수 없습니다.")
		return true
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadOnly})
	if err == nil {
		defer tx.Rollback(ctx)
		if admin {
			_, err = s.authenticateAdmin(ctx, tx, r.Header.Get("Authorization"))
		} else {
			_, err = s.authenticate(ctx, tx, r.Header.Get("Authorization"))
		}
	}
	if err != nil {
		writeCoreFailure(w, r, err, "요청 권한을 확인할 수 없습니다.")
	} else {
		status := http.StatusUnprocessableEntity
		if len(raw) > 0 && !json.Valid(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})) {
			// The original app's ValueError handler returns 400 when a
			// rejected non-finite input cannot be serialized as JSON.
			status = http.StatusBadRequest
		}
		message := "요청 필드 또는 조회 조건이 올바르지 않습니다."
		if len(modelDetail) == 1 {
			message = modelDetail[0]
		}
		detail(w, status, message)
	}
	return true
}

// Python's JSON decoder accepts these numeric tokens before model validation.
// Replace them only outside strings for the syntax/auth ordering check. The
// existing model parsers still reject non-finite persisted values.
func coreJSONSyntaxValid(raw []byte) bool {
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	if json.Valid(raw) {
		return true
	}
	normalized := bytes.Clone(raw)
	quoted, escaped := false, false
	for i := 0; i < len(normalized); i++ {
		c := normalized[i]
		if quoted {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		if c == '"' {
			quoted = true
			continue
		}
		for _, token := range []string{"-Infinity", "Infinity", "NaN"} {
			if (i == 0 || strings.ContainsRune(" \t\r\n:[,", rune(normalized[i-1]))) && bytes.HasPrefix(normalized[i:], []byte(token)) {
				normalized[i] = '0'
				for j := 1; j < len(token); j++ {
					normalized[i+j] = ' '
				}
				i += len(token) - 1
				break
			}
		}
	}
	return json.Valid(normalized)
}

func (s *server) rejectCoreMethod(w http.ResponseWriter, r *http.Request, allow string) bool {
	if s.upstream != nil {
		return false
	}
	w.Header().Set("Allow", allow)
	detail(w, http.StatusMethodNotAllowed, "Method Not Allowed")
	return true
}

func writeCoreFailure(w http.ResponseWriter, r *http.Request, err error, fallback string) {
	if errors.Is(err, errUnauthorized) {
		message := "토큰이 유효하지 않거나 폐기됐습니다."
		if auth := r.Header.Get("Authorization"); auth == "" {
			message = "Core 접속 토큰을 입력하세요."
		} else if !strings.HasPrefix(auth, "Bearer ") {
			message = "인증 형식이 올바르지 않습니다."
		}
		detail(w, 401, message)
		return
	}
	var contract *coreHTTPError
	if errors.As(err, &contract) {
		detail(w, contract.Status, contract.Message)
	} else {
		detail(w, 503, fallback)
	}
}

// A compatibility handler must receive every original byte, even after the
// bounded parser rejects a body. Never trust forwarded identities on replay.
func readCoreJSONBody(r *http.Request) ([]byte, bool) {
	return readCoreJSONBodyLimit(r, 1<<20)
}

func readCoreJSONBodyLimit(r *http.Request, limit int64) ([]byte, bool) {
	if content := r.Header.Get("Content-Type"); content != "" {
		kind, _, err := mime.ParseMediaType(content)
		if err != nil || (kind != "application/json" && !(strings.HasPrefix(kind, "application/") && strings.HasSuffix(kind, "+json"))) {
			return nil, false
		}
	}
	original := r.Body
	raw, err := io.ReadAll(io.LimitReader(original, limit+1))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(raw), original), original}
	return raw, err == nil && int64(len(raw)) <= limit
}
