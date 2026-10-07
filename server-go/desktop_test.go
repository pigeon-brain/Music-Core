package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestDesktopFolderGrants(t *testing.T) {
	token := "synthetic-desktop-folder-owner-token"
	s := newServer(nil, token, nil)
	s.lifecycle = &standaloneLifecycle{config: standaloneSettings{desktop: true}}
	root := t.TempDir()
	expected, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	expected, err = filepath.Abs(expected)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "song.wav")
	if err := os.WriteFile(file, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	request := func(method, auth string, body any) int {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "/api/desktop/allow-folder", bytes.NewReader(raw))
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		if !s.serveDesktop(w, r) {
			t.Error("desktop grant route was not owned")
		}
		return w.Code
	}
	for _, check := range []struct {
		method, auth string
		body         any
		status       int
	}{
		{"POST", "", map[string]any{"path": root}, 403},
		{"POST", "Bearer wrong", map[string]any{"path": root}, 403},
		{"GET", "Bearer " + token, nil, 405},
		{"POST", "Bearer " + token, map[string]any{"path": 2}, 422},
		{"POST", "Bearer " + token, map[string]any{"path": root, "extra": true}, 422},
		{"POST", "Bearer " + token, map[string]any{"path": file}, 400},
		{"POST", "Bearer " + token, map[string]any{"path": filepath.Join(root, "missing")}, 400},
		{"POST", "Bearer " + token, map[string]any{"path": root}, 200},
	} {
		if got := request(check.method, check.auth, check.body); got != check.status {
			t.Fatalf("grant got %d, want %d", got, check.status)
		}
	}
	var workers sync.WaitGroup
	for range 16 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for range 32 {
				request(http.MethodPost, "Bearer "+token, map[string]any{"path": root})
				_ = s.standaloneAllowedRoots()
			}
		}()
	}
	workers.Wait()
	roots := s.standaloneAllowedRoots()
	if len(roots) != 1 || roots[0] != expected {
		t.Fatal("grants were duplicated or changed")
	}
	roots[0] = "caller must not mutate policy"
	if s.standaloneAllowedRoots()[0] != expected {
		t.Fatal("policy snapshot aliases live roots")
	}
	s.lifecycle.config.desktop = false
	if s.serveDesktop(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/desktop/allow-folder", nil)) {
		t.Fatal("ordinary server acquired dynamic root endpoint")
	}
}
