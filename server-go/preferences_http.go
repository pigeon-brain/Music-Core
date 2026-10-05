package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

func (s *server) servePreferences(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodPatch {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	var id string
	album := false
	if len(parts) == 4 && parts[0] == "api" && parts[1] == "assets" && parts[3] == "preferences" {
		id = parts[2]
	} else if len(parts) == 5 && parts[0] == "api" && parts[1] == "browse" && parts[2] == "albums" && parts[4] == "preferences" {
		album = true
		var err error
		id, err = tracksUUID(parts[3])
		if err != nil {
			return false
		}
	} else {
		return false
	}
	if id == "" {
		return false
	}
	var input preferenceInput
	if r.Method == http.MethodPatch {
		if content := r.Header.Get("Content-Type"); content != "" {
			kind, _, err := mime.ParseMediaType(content)
			if err != nil || (kind != "application/json" && !(strings.HasPrefix(kind, "application/") && strings.HasSuffix(kind, "+json"))) {
				return false
			}
		}
		original := r.Body
		raw, err := io.ReadAll(io.LimitReader(original, (1<<20)+1))
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(raw), original), original}
		if err != nil || len(raw) > 1<<20 {
			return false
		}
		input, err = parsePreferenceInput(raw)
		if err != nil {
			return false
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	var result []byte
	var err error
	if r.Method == http.MethodPatch {
		result, err = s.writePreference(ctx, r.Header.Get("Authorization"), id, album, input)
	} else {
		result, err = s.readPreference(ctx, r.Header.Get("Authorization"), id, album)
	}
	if errors.Is(err, errTracksReleaseCycle) {
		return false
	}
	if errors.Is(err, errUnauthorized) {
		message := "토큰이 유효하지 않거나 폐기됐습니다."
		if auth := r.Header.Get("Authorization"); auth == "" {
			message = "Core 접속 토큰을 입력하세요."
		} else if !strings.HasPrefix(auth, "Bearer ") {
			message = "인증 형식이 올바르지 않습니다."
		}
		detail(w, 401, message)
		return true
	}
	if err != nil {
		var contract *preferenceError
		if errors.As(err, &contract) {
			detail(w, contract.Status, contract.Message)
		} else {
			detail(w, 503, "좋아요·별점을 처리할 수 없습니다.")
		}
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Music-Core-Preferences", "go-postgresql")
	_, _ = w.Write(result)
	return true
}
