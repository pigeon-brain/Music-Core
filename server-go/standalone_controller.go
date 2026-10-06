package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type standaloneController struct{ directory *os.File }

func standaloneControllerDefault() string {
	candidates := []string{filepath.Join("controller", "dist"), filepath.Join("..", "controller", "dist")}
	if executable, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(executable), "controller", "dist"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(filepath.Join(candidate, "index.html")); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return candidates[0]
}

func newStandaloneController(directory string) *standaloneController {
	controller := &standaloneController{}
	canonical, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return controller
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return controller
	}
	controller.directory, _ = standaloneOpenDirectory(canonical)
	return controller
}

func (c *standaloneController) close() {
	if c != nil && c.directory != nil {
		c.directory.Close()
	}
}

func (s *server) serveStandaloneController(w http.ResponseWriter, r *http.Request) bool {
	if s.lifecycle == nil {
		return false
	}
	name := ""
	switch r.URL.Path {
	case "/":
		name = "index.html"
	case "/connect.html":
		name = "connect.html"
	case "/THIRD_PARTY_NOTICES.txt":
		name = "THIRD_PARTY_NOTICES.txt"
	case "/Unicode-LICENSE.txt":
		name = "Unicode-LICENSE.txt"
	default:
		if !strings.HasPrefix(r.URL.Path, "/assets/") {
			return false
		}
		name = strings.TrimPrefix(r.URL.Path, "/")
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		detail(w, 405, "Method Not Allowed")
		return true
	}
	// Only explicit controller assets are eligible. Never use an HTML fallback
	// for unknown API routes, missing JavaScript, or traversal-like paths.
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." || strings.Contains(part, "\\") || strings.ContainsRune(part, 0) {
			detail(w, 404, "Not Found")
			return true
		}
	}
	controller := s.lifecycle.controller
	if controller == nil || controller.directory == nil {
		if name == "index.html" {
			detail(w, 503, "Controller를 먼저 빌드하세요: cd controller && npm ci && npm run build")
		} else {
			detail(w, 404, "Controller build is unavailable")
		}
		return true
	}
	file, err := standaloneOpenStatic(controller.directory, name)
	if err != nil {
		if name == "index.html" {
			detail(w, 503, "Controller build is unavailable")
		} else {
			detail(w, 404, "Not Found")
		}
		return true
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		detail(w, 404, "Not Found")
		return true
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if strings.HasSuffix(name, ".html") {
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
	return true
}
