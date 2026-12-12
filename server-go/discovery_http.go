package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Enabled with an explicitly configured discovery runtime in the isolated
// owner. The pilot CLI remains unchanged until all Core owners are migrated.
func (s *server) serveDiscovery(w http.ResponseWriter, r *http.Request) bool {
	if (r.URL.Path == analysisRetryPath || strings.HasPrefix(r.URL.Path, analysisRetryPath+"/")) && (s.discovery != nil || s.lifecycle != nil) {
		s.serveAnalysisRetry(w, r)
		return true
	}
	if r.URL.Path == "/api/discovery/track-analysis" && (s.discovery != nil || s.lifecycle != nil) {
		s.serveTrackAnalysis(w, r)
		return true
	}
	if r.URL.Path == "/api/discovery/analysis-status" && (s.discovery != nil || s.lifecycle != nil) {
		s.serveAnalysisStatus(w, r)
		return true
	}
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
	raw, valid := readCoreJSONBody(r)
	input, err := parseDiscoveryPreviewInput(raw)
	if !valid || err != nil {
		return s.rejectCoreValidation(w, r, raw, false)
	}
	if _, err := s.playbackActor(ctx, authorization); err != nil {
		writeCoreFailure(w, r, err, "추천 인증을 확인할 수 없습니다.")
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
