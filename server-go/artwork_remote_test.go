package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestArtworkRemoteTransport(t *testing.T) {
	raster := artworkHTTPRaster(t)
	for _, example := range []struct {
		name         string
		size, status int
	}{
		{"identity", 0, 200}, {"gzip", 384, 200}, {"redirect", 0, 502}, {"html", 0, 502},
		{"oversized_thumbnail", 384, 502}, {"oversized_original", 0, 413}, {"unknown_encoding", 0, 502},
	} {
		t.Run(example.name, func(t *testing.T) {
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/rest/getCoverArt.view" || r.ParseForm() != nil || r.PostForm.Get("id") != "cover" {
					t.Error("unexpected provider request/redirect")
					http.Error(w, "bad", 500)
					return
				}
				switch example.name {
				case "gzip":
					w.Header().Set("Content-Encoding", "gzip")
					compressed := gzip.NewWriter(w)
					compressed.Write(raster)
					compressed.Close()
				case "redirect":
					w.Header().Set("Location", "/untrusted")
					w.WriteHeader(302)
				case "html":
					io.WriteString(w, "<html>synthetic provider error</html>")
				case "unknown_encoding":
					w.Header().Set("Content-Encoding", "synthetic")
					w.Write(raster)
				case "oversized_thumbnail", "oversized_original":
					w.Write([]byte{0xff, 0xd8, 0xff})
					limit := int64(8 << 20)
					if example.size == 0 {
						limit = 32 << 20
					}
					io.CopyN(w, strings.NewReader(strings.Repeat("a", 1<<20)), 1<<20)
					// A repeated small source generates the bounded oversized body;
					// the fixture itself never keeps a 32MiB source allocation.
					chunk := bytes.Repeat([]byte{'a'}, 32<<10)
					for sent := int64(1<<20) + 3; sent < limit+1; sent += int64(len(chunk)) {
						if _, err := w.Write(chunk); err != nil {
							break
						}
					}
				default:
					w.Write(raster)
				}
			}))
			defer provider.Close()
			source := &remoteMedia{base: provider.URL, username: "synthetic", password: "synthetic", client: provider.Client()}
			art, err := source.artwork(context.Background(), "cover", example.size)
			if example.status == 200 {
				if err != nil || !bytes.Equal(art.data, raster) || art.mime != "image/png" {
					t.Fatal("bounded identity/gzip body contract")
				}
			} else {
				var core *coreHTTPError
				var media *mediaFailure
				status := 0
				if errors.As(err, &core) {
					status = core.Status
				} else if errors.As(err, &media) {
					status = media.status
				}
				if status != example.status || len(art.data) != 0 {
					t.Fatalf("unexpected sanitized failure %d", status)
				}
			}
		})
	}
	t.Run("cancel_active_body", func(t *testing.T) {
		entered, exited := make(chan struct{}), make(chan struct{})
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			close(entered)
			<-r.Context().Done()
			close(exited)
		}))
		defer provider.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		source := &remoteMedia{base: provider.URL, username: "synthetic", password: "synthetic", client: provider.Client()}
		result := make(chan error, 1)
		go func() { _, err := source.artwork(ctx, "cover", 0); result <- err }()
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("provider did not start")
		}
		cancel()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatal("request cancellation lost")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("body cancellation blocked")
		}
		select {
		case <-exited:
		case <-time.After(3 * time.Second):
			t.Fatal("provider body retained")
		}
	})
}
