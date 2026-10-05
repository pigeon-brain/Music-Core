package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// Enabled with an explicitly configured discovery runtime in the isolated
// owner. The pilot CLI remains unchanged until all Core owners are migrated.
func (s *server) serveDiscovery(w http.ResponseWriter, r *http.Request) bool {
	if s.discovery == nil || r.URL.Path != "/api/discovery/preview" {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Music-Core-Discovery", "go-postgresql")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		detail(w, 405, "Method Not Allowed")
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	authorization := r.Header.Get("Authorization")
	if _, err := s.playbackActor(ctx, authorization); err != nil {
		writeCoreFailure(w, r, err, "추천 인증을 확인할 수 없습니다.")
		return true
	}
	raw, valid := readCoreJSONBody(r)
	input, err := parseDiscoveryPreviewInput(raw)
	if !valid || err != nil {
		// Native rejection: unsupported input is never sent to the old writer.
		// Recipe-specific detailed Pydantic locations remain a separate boundary.
		w.WriteHeader(422)
		_ = json.NewEncoder(w).Encode(map[string]any{"detail": []map[string]any{
			playbackHTTPValueError([]any{"body"}, "추천 조건의 항목이 올바르지 않습니다.", nil),
		}})
		return true
	}
	result, err := s.previewDiscovery(ctx, authorization, input, nil, nil)
	if err != nil {
		writeCoreFailure(w, r, err, "추천 후보를 불러올 수 없습니다.")
		return true
	}
	_ = json.NewEncoder(w).Encode(result)
	return true
}
