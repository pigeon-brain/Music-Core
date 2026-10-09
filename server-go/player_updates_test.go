package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlayerUpdateFileBoundary(t *testing.T) {
	root := t.TempDir()
	name := "MusicCore-0.4.2-Setup-x64.exe"
	dir := filepath.Join(root, "files", "0.4.2")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("synthetic-installer"), 0600); err != nil {
		t.Fatal(err)
	}
	feed := map[string]any{"version": "0.4.2", "published": true, "platforms": []string{"windows"}, "notes": []string{}, "installers": map[string]playerInstaller{"windows": {Name: name, Bytes: 20, SHA256: strings.Repeat("a", 64)}}}
	raw, _ := json.Marshal(feed)
	if err := os.WriteFile(filepath.Join(root, "player-update.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	controller := newStandaloneController(root)
	defer controller.close()
	for _, path := range []string{"/api/player-updates/files/0.4.1/" + name, "/api/player-updates/files/0.4.2/../player-update.json", "/api/player-updates/files/0.4.2/connections.json"} {
		response := httptest.NewRecorder()
		servePlayerUpdateFile(response, httptest.NewRequest("GET", path, nil), controller.directory)
		if response.Code != 404 {
			t.Fatalf("unsafe path status %d", response.Code)
		}
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest("GET", "/api/player-updates/files/0.4.2/"+name, nil)
	request.Header.Set("Range", "bytes=0-3")
	servePlayerUpdateFile(response, request, controller.directory)
	if response.Code != 503 {
		t.Fatalf("mismatched installer bytes accepted: %d", response.Code)
	}
	feed["installers"] = map[string]playerInstaller{"windows": {Name: name, Bytes: 19, SHA256: strings.Repeat("a", 64)}}
	raw, _ = json.Marshal(feed)
	os.WriteFile(filepath.Join(root, "player-update.json"), raw, 0600)
	response = httptest.NewRecorder()
	servePlayerUpdateFile(response, request, controller.directory)
	if response.Code != 206 || response.Body.String() != "synt" {
		t.Fatalf("range failed: %d %s", response.Code, response.Body.String())
	}
	response = httptest.NewRecorder()
	(&server{}).servePlayerUpdates(response, request)
	if response.Code != 401 {
		t.Fatal("anonymous installer served")
	}
	outside := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(outside, []byte("synthetic-installer"), 0600)
	os.Remove(filepath.Join(dir, name))
	os.Symlink(outside, filepath.Join(dir, name))
	response = httptest.NewRecorder()
	servePlayerUpdateFile(response, request, controller.directory)
	if response.Code != 404 {
		t.Fatal("symlink installer served")
	}
}
