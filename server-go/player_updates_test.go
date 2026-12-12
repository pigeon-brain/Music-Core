package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlayerUpdateFileBoundary(t *testing.T) {
	root := t.TempDir()
	publisher, signingKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	writeFeed := func(raw []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "player-update.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		signature := base64.StdEncoding.EncodeToString(ed25519.Sign(signingKey, raw))
		if err := os.WriteFile(filepath.Join(root, "player-update.sig"), []byte(signature+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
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
	writeFeed(raw)
	controller := newStandaloneController(root)
	defer controller.close()
	for _, path := range []string{"/api/player-updates/files/0.4.1/" + name, "/api/player-updates/files/0.4.2/../player-update.json", "/api/player-updates/files/0.4.2/connections.json"} {
		response := httptest.NewRecorder()
		servePlayerUpdateFile(response, httptest.NewRequest("GET", path, nil), controller.directory, publisher)
		if response.Code != 404 {
			t.Fatalf("unsafe path status %d", response.Code)
		}
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest("GET", "/api/player-updates/files/0.4.2/"+name, nil)
	request.Header.Set("Range", "bytes=0-3")
	servePlayerUpdateFile(response, request, controller.directory, publisher)
	if response.Code != 503 {
		t.Fatalf("mismatched installer bytes accepted: %d", response.Code)
	}
	feed["installers"] = map[string]playerInstaller{"windows": {Name: name, Bytes: 19, SHA256: strings.Repeat("a", 64)}}
	raw, _ = json.Marshal(feed)
	writeFeed(raw)
	response = httptest.NewRecorder()
	servePlayerUpdateFile(response, request, controller.directory, publisher)
	if response.Code != 206 || response.Body.String() != "synt" {
		t.Fatalf("range failed: %d %s", response.Code, response.Body.String())
	}
	manifestURL := "/api/player-updates/player-update.json"
	for _, method := range []string{"GET", "HEAD"} {
		response = httptest.NewRecorder()
		servePlayerUpdateFile(response, httptest.NewRequest(method, manifestURL, nil), controller.directory, publisher)
		sig, err := base64.StdEncoding.DecodeString(response.Header().Get("X-Music-Core-Update-Signature"))
		if response.Code != 200 || err != nil || !ed25519.Verify(publisher, raw, sig) {
			t.Fatalf("%s did not serve the verified manifest", method)
		}
		if method == "HEAD" && response.Body.Len() != 0 || method == "GET" && !bytes.Equal(response.Body.Bytes(), raw) {
			t.Fatalf("%s did not preserve manifest bytes", method)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "player-update.json"), append(bytes.Clone(raw), '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{manifestURL, request.URL.Path} {
		response = httptest.NewRecorder()
		servePlayerUpdateFile(response, httptest.NewRequest("GET", url, nil), controller.directory, publisher)
		if response.Code != 503 || response.Header().Get("X-Music-Core-Update-Signature") != "" {
			t.Fatalf("mismatched manifest and signature served: %d", response.Code)
		}
	}
	writeFeed(raw)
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
	servePlayerUpdateFile(response, request, controller.directory, publisher)
	if response.Code != 404 {
		t.Fatal("symlink installer served")
	}
}

func TestPlayerUpdatePublisherMatchesPlayerKey(t *testing.T) {
	data, err := os.ReadFile("../platforms/desktop/player-update-ed25519.pub")
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		t.Fatal("invalid player publisher key")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	playerKey, ok := key.(ed25519.PublicKey)
	if !ok || !bytes.Equal(playerKey, playerUpdatePublisher) {
		t.Fatal("server and players trust different update publishers")
	}
}
