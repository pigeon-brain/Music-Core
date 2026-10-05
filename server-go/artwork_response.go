package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
)

// Normal thumbnails are conditional per user. Original views and offline
// downloads never revalidate retained bytes from a browser/server cache.
func writeArtworkResponse(w http.ResponseWriter, r *http.Request, data []byte, mime string, size int, offline bool, user string) {
	if len(data) == 0 {
		w.Header().Set("Cache-Control", "private, no-store")
		w.WriteHeader(204)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if offline {
		digest := sha256.Sum256(data)
		hexDigest := hex.EncodeToString(digest[:])
		w.Header().Set("X-Content-SHA256", hexDigest)
		w.Header().Set("ETag", `"`+hexDigest+`"`)
		w.Header().Set("Cache-Control", "private, no-store")
	} else {
		w.Header().Set("Vary", "Authorization, X-Music-User")
		if size == 0 {
			w.Header().Set("Cache-Control", "private, no-store")
		} else {
			hash := sha256.New()
			hash.Write([]byte(user))
			hash.Write([]byte{0})
			hash.Write(data)
			etag := `"` + hex.EncodeToString(hash.Sum(nil)) + `"`
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", "private, no-cache")
			for _, candidate := range strings.Split(r.Header.Get("If-None-Match"), ",") {
				candidate = strings.TrimPrefix(strings.TrimSpace(candidate), "W/")
				if candidate == etag || candidate == "*" {
					// Starlette's 304 has no Content-Type or Content-Length.
					w.Header().Del("Content-Type")
					w.WriteHeader(304)
					return
				}
			}
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(200)
	if r.Method != http.MethodHead {
		w.Write(data)
	}
}
