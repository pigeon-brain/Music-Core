package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func (s *server) standaloneAllowedRoots() []string {
	l := s.lifecycle
	l.rootMu.RLock()
	defer l.rootMu.RUnlock()
	return append(append([]string(nil), l.config.allowedRoots...), l.desktopRoots...)
}

// Only the explicit desktop child may restore its persisted library grants.
// Ordinary server registration remains restricted to MUSIC_ALLOWED_ROOTS.
func (s *server) restoreDesktopRoots(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT root FROM libraries ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var root string
		if err = rows.Scan(&root); err != nil {
			return err
		}
		if !strings.HasPrefix(root, "navidrome:") {
			s.lifecycle.desktopRoots = append(s.lifecycle.desktopRoots, root)
		}
	}
	return rows.Err()
}

func (s *server) serveDesktop(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/api/desktop/allow-folder" || s.lifecycle == nil || !s.lifecycle.config.desktop {
		return false
	}
	header := r.Header.Get("Authorization")
	digest := sha256.Sum256([]byte(strings.TrimPrefix(header, "Bearer ")))
	if !strings.HasPrefix(header, "Bearer ") || subtle.ConstantTimeCompare(digest[:], s.adminDigest[:]) != 1 {
		detail(w, 403, "폴더 선택 권한이 없습니다.")
		return true
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		detail(w, 405, "Method Not Allowed")
		return true
	}
	raw, ok := readCoreJSONBody(r)
	var body map[string]any
	if !ok || !documentJSONUnicode(raw) || tracksDecode(raw, &body) != nil || len(body) != 1 {
		detail(w, 422, "음악 폴더 경로를 확인하세요.")
		return true
	}
	root, valid := body["path"].(string)
	if !valid || utf8.RuneCountInString(root) < 1 || utf8.RuneCountInString(root) > 2000 || strings.ContainsRune(root, 0) {
		detail(w, 422, "음악 폴더 경로를 확인하세요.")
		return true
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err == nil {
		resolved, err = filepath.Abs(resolved)
	}
	if err != nil {
		detail(w, 400, "폴더를 읽을 수 없습니다.")
		return true
	}
	directory, _, validate, err := standaloneRegistrationRoot(root, resolved)
	if err != nil {
		detail(w, 400, "음악 폴더를 선택하세요.")
		return true
	}
	defer directory.Close()
	l := s.lifecycle
	l.rootMu.Lock()
	defer l.rootMu.Unlock()
	if validate() != nil {
		detail(w, 409, "음악 폴더 연결이 변경됐습니다. 다시 선택하세요.")
		return true
	}
	for _, old := range l.desktopRoots {
		if old == resolved {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(map[string]bool{"allowed": true})
			return true
		}
	}
	l.desktopRoots = append(l.desktopRoots, resolved)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]bool{"allowed": true})
	return true
}
