package main

import (
	"bytes"
	"container/list"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"golang.org/x/image/webp"
)

// Explicit opt-in, synthetic TCP/DB measurement. It compares the old Go CLI
// renderer with the native owner, not a Python HTTP server or whole Core.
func TestArtworkHTTPMeasurement(t *testing.T) {
	destination := os.Getenv("MUSIC_GO_ARTWORK_HTTP_MEASUREMENT")
	binary := os.Getenv("MUSIC_GO_ARTWORK_NATIVE_WORKER")
	if destination == "" || binary == "" {
		t.Skip("requires native worker and explicit HTTP measurement destination")
	}
	type block struct {
		Mode   string               `json:"mode"`
		Values map[string][]float64 `json:"values_ms"`
	}
	blocks := make([]block, 0, 4)
	for i, mode := range []string{"cli", "native", "native", "cli"} {
		b := block{Mode: mode, Values: map[string][]float64{}}
		t.Run(strconv.Itoa(i)+"_"+mode, func(t *testing.T) {
			worker := ""
			if mode == "native" {
				worker = binary
			}
			testArtworkHTTPPostgres(t, worker, func(request artworkHTTPTestRequest, cache *artworkRuntime, local, remote string, raster []byte) {
				if cache.directory != nil {
					t.Fatal("measurement must exclude SSD hits")
				}
				clear := func() {
					cache.mu.Lock()
					defer cache.mu.Unlock()
					if len(cache.pending) != 0 {
						t.Fatal("measurement request still owns a cache flight")
					}
					cache.items = map[string]*list.Element{}
					cache.lru.Init()
					cache.bytes = 0
				}
				check := func(response *httptest.ResponseRecorder, status int, original bool) {
					if response.Code != status {
						t.Fatal("synthetic HTTP measurement status", response.Code)
					}
					if status == 304 {
						if response.Body.Len() != 0 {
							t.Fatal("304 transferred pixels")
						}
						return
					}
					if original {
						if !bytes.Equal(response.Body.Bytes(), raster) || response.Header().Get("Cache-Control") != "private, no-store" {
							t.Fatal("original bytes or no-store changed")
						}
						return
					}
					config, err := webp.DecodeConfig(bytes.NewReader(response.Body.Bytes()))
					if err != nil || config.Width != 384 || config.Height != 192 || response.Header().Get("Content-Type") != "image/webp" {
						t.Fatal("measurement returned wrong thumbnail")
					}
				}
				for _, test := range []struct {
					name, path string
					cold       bool
					status     int
					original   bool
				}{
					{"original", local, false, 200, true},
					{"local_uncached_384", local + "?size=384", true, 200, false},
					{"local_RAM_hit_384", local + "?size=384", false, 200, false},
					{"local_authorized_304", local + "?size=384", false, 304, false},
					{"remote_uncached_384", remote + "?size=384", true, 200, false},
				} {
					etag := ""
					if test.status == 304 {
						response := request("GET", test.path, "")
						check(response, 200, false)
						etag = response.Header().Get("ETag")
						if etag == "" {
							t.Fatal("conditional measurement has no ETag")
						}
					}
					for n := range 30 {
						if test.cold {
							clear()
						}
						started := time.Now()
						response := request("GET", test.path, etag)
						elapsed := float64(time.Since(started).Nanoseconds()) / 1e6
						check(response, test.status, test.original)
						if n >= 10 { // Identical ten-request warmup per task and block.
							b.Values[test.name] = append(b.Values[test.name], elapsed)
						}
					}
				}
			})
		})
		blocks = append(blocks, b)
	}
	data, err := json.MarshalIndent(blocks, "", "  ")
	if err != nil || os.WriteFile(destination, data, 0600) != nil {
		t.Fatal("failed to save synthetic HTTP timing")
	}
}
