package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Release files are provisioned by the administrator. No URL proxy, upload,
// GitHub token or music-library path is accepted from an API caller.
var playerUpdateVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
var playerUpdateDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

// Same publisher provisioned in the Windows, Linux and Android players.
var playerUpdatePublisher = ed25519.PublicKey{0x26, 0x7a, 0xd0, 0x71, 0x82, 0xd5, 0x6c, 0x87, 0x76, 0x34, 0xc3, 0x2c, 0x33, 0xd8, 0xb3, 0x03, 0xd1, 0x78, 0x60, 0xdc, 0x22, 0x7f, 0x70, 0x23, 0x0d, 0x85, 0x99, 0x9b, 0xa7, 0x8b, 0x04, 0xe1}

type playerInstaller struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	SHA512 string `json:"sha512"`
}
type playerUpdateFeed struct {
	Version    string                     `json:"version"`
	Published  bool                       `json:"published"`
	Installers map[string]playerInstaller `json:"installers"`
}

func readPlayerUpdateFeed(directory *os.File) ([]byte, playerUpdateFeed, error) {
	var feed playerUpdateFeed
	file, err := standaloneOpenStatic(directory, "player-update.json")
	if err != nil {
		return nil, feed, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 16385))
	if err != nil || len(raw) > 16384 {
		return nil, feed, errors.New("invalid update manifest")
	}
	if err = json.Unmarshal(raw, &feed); err != nil || !feed.Published || !playerUpdateVersion.MatchString(feed.Version) {
		return nil, feed, errors.New("invalid update manifest")
	}
	for platform, item := range feed.Installers {
		expected := ""
		switch platform {
		case "windows":
			expected = "MusicCore-" + feed.Version + "-Setup-x64.exe"
		case "linux":
			expected = "MusicCore-" + feed.Version + "-x64.AppImage"
		case "android":
			expected = "MusicCore-" + feed.Version + "-dev.apk"
		default:
			return nil, feed, errors.New("invalid update platform")
		}
		if item.Name != expected || item.Bytes <= 0 || item.Bytes > 1_000_000_000 || !playerUpdateDigest.MatchString(item.SHA256) {
			return nil, feed, errors.New("invalid update file")
		}
	}
	return raw, feed, nil
}

func readPlayerUpdateSignature(directory *os.File, manifest []byte, key ed25519.PublicKey) (string, error) {
	signature, err := standaloneOpenStatic(directory, "player-update.sig")
	if err != nil {
		return "", err
	}
	defer signature.Close()
	data, err := io.ReadAll(io.LimitReader(signature, 91))
	if err != nil || len(data) > 90 {
		return "", errors.New("invalid update signature")
	}
	value := strings.TrimSpace(string(data))
	if len(value) != base64.StdEncoding.EncodedLen(ed25519.SignatureSize) {
		return "", errors.New("invalid update signature")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, manifest, decoded) {
		return "", errors.New("invalid update signature")
	}
	return value, nil
}

func servePlayerUpdateFile(w http.ResponseWriter, r *http.Request, directory *os.File, publisher ed25519.PublicKey) {
	raw, feed, err := readPlayerUpdateFeed(directory)
	if err != nil {
		detail(w, 404, "Player update unavailable")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	value, err := readPlayerUpdateSignature(directory, raw, publisher)
	if err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		detail(w, status, "Player update signature unavailable")
		return
	}
	if r.URL.Path == "/api/player-updates/player-update.json" {
		w.Header().Set("X-Music-Core-Update-Signature", value)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if r.Method != http.MethodHead {
			_, _ = w.Write(raw)
		}
		return
	}
	prefix := "/api/player-updates/files/" + feed.Version + "/"
	name := strings.TrimPrefix(r.URL.Path, prefix)
	if !strings.HasPrefix(r.URL.Path, prefix) {
		detail(w, 404, "Not Found")
		return
	}
	var item playerInstaller
	for _, candidate := range feed.Installers {
		if candidate.Name == name {
			item = candidate
			break
		}
	}
	if item.Name == "" {
		detail(w, 404, "Not Found")
		return
	}
	file, err := standaloneOpenStatic(directory, "files/"+feed.Version+"/"+item.Name)
	if err != nil {
		detail(w, 404, "Not Found")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() != item.Bytes {
		detail(w, 503, "Player update file unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("ETag", `"`+item.SHA256+`"`)
	http.ServeContent(w, r, item.Name, info.ModTime(), file)
}

func (s *server) servePlayerUpdates(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/api/player-updates/") {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		detail(w, 405, "Method Not Allowed")
		return true
	}
	// Authenticate even when no release is installed. Browser auto-auth policy
	// is applied by ServeHTTP; a native player supplies its saved Core bearer.
	if r.Header.Get("Authorization") == "" {
		detail(w, 401, "Unauthorized")
		return true
	}
	if s.pool == nil {
		detail(w, 503, "Database unavailable")
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		detail(w, 503, "Database unavailable")
		return true
	}
	defer tx.Rollback(ctx)
	_, err = s.authenticate(ctx, tx, r.Header.Get("Authorization"))
	if err != nil {
		if errors.Is(err, errUnauthorized) {
			detail(w, 401, "Unauthorized")
		} else {
			detail(w, 503, "Database unavailable")
		}
		return true
	}
	if err = tx.Commit(ctx); err != nil {
		detail(w, 503, "Database unavailable")
		return true
	}
	if s.lifecycle == nil || s.lifecycle.updates == nil || s.lifecycle.updates.directory == nil {
		detail(w, 404, "Player update unavailable")
		return true
	}
	servePlayerUpdateFile(w, r, s.lifecycle.updates.directory, playerUpdatePublisher)
	return true
}
