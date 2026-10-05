package main

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
)

type coreHTTPError struct {
	Status  int
	Message string
}

func (e *coreHTTPError) Error() string { return e.Message }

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
