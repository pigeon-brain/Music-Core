package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
)

func (s *server) servePreferences(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	var id string
	album := false
	if len(parts) == 4 && parts[0] == "api" && parts[1] == "assets" && parts[3] == "preferences" {
		id = parts[2]
	} else if len(parts) == 5 && parts[0] == "api" && parts[1] == "browse" && parts[2] == "albums" && parts[4] == "preferences" {
		album = true
		id = parts[3]
	} else {
		return false
	}
	if id == "" {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPatch {
		return s.rejectCoreMethod(w, r, "GET, PATCH")
	}
	var input preferenceInput
	var raw []byte
	if r.Method == http.MethodPatch {
		var ok bool
		raw, ok = readCoreJSONBody(r)
		if !ok {
			return s.rejectCoreValidation(w, r, raw, false)
		}
		var err error
		input, err = parsePreferenceInput(raw)
		if err != nil {
			return s.rejectCoreValidation(w, r, raw, false)
		}
	}
	if album {
		var err error
		id, err = tracksUUID(id)
		if err != nil {
			return s.rejectCoreValidation(w, r, raw, false)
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
		if s.upstream != nil {
			return false
		}
		detail(w, 503, "앨범 정보를 확인할 수 없습니다.")
		return true
	}
	if err != nil {
		writeCoreFailure(w, r, err, "좋아요·별점을 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Music-Core-Preferences", "go-postgresql")
	_, _ = w.Write(result)
	return true
}
