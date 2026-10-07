package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func (s *server) serveUserData(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	asset := ""
	offline, history := r.URL.Path == "/api/offline/history", false
	if r.URL.Path == "/api/history" || offline {
		if r.Method != http.MethodPost {
			return s.rejectCoreMethod(w, r, "POST")
		}
		history = true
	} else if len(parts) == 4 && parts[0] == "api" && parts[1] == "assets" && parts[3] == "user-tags" && parts[2] != "" {
		if r.Method != http.MethodPut {
			return s.rejectCoreMethod(w, r, "PUT")
		}
		asset = parts[2]
	} else {
		return false
	}
	raw, ok := readCoreJSONBody(r)
	if !ok {
		return s.rejectCoreValidation(w, r, raw, false)
	}
	var tags tagsInput
	var event historyInput
	var err error
	if history {
		event, err = parseHistoryInput(raw, offline, time.Now().UTC())
	} else {
		tags, err = parseTagsInput(raw)
	}
	if err != nil {
		return s.rejectCoreValidation(w, r, raw, false)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	var result map[string]any
	if history {
		result, err = s.writeHistory(ctx, r.Header.Get("Authorization"), event, offline)
	} else {
		result, err = s.writeTags(ctx, r.Header.Get("Authorization"), asset, tags)
	}
	if err != nil {
		var constraint *pgconn.PgError
		if errors.As(err, &constraint) && strings.HasPrefix(constraint.Code, "23") {
			message := "이미 등록됐거나 다른 요청과 충돌했습니다. 새로고침하세요."
			if history && !offline {
				message = "같은 이벤트 ID의 내용이 다릅니다."
			}
			err = &coreHTTPError{409, message}
		}
		writeCoreFailure(w, r, err, "사용자 태그·청취 기록을 저장할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Music-Core-User-Data", "go-postgresql")
	_ = json.NewEncoder(w).Encode(result)
	return true
}
