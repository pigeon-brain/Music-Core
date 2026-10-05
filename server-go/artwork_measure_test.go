package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// Explicit measurement gate, excluded from the correctness selector. Compare
// with core.artwork_renderer on the very same synthetic source bytes/size.
func TestArtworkMeasurement(t *testing.T) {
	path := os.Getenv("MUSIC_GO_ARTWORK_MEASUREMENT")
	if path == "" {
		t.Skip("requires explicit synthetic measurement destination")
	}
	result := map[string][]float64{}
	render := artworkResize
	if binary := os.Getenv("MUSIC_GO_ARTWORK_NATIVE_WORKER"); binary != "" {
		r := newArtworkNativeRenderer(binary)
		defer r.close()
		render = r.resize
	}
	for _, example := range artworkRenderCases(t) {
		switch example.Name {
		case "jpeg_RGB_384", "png_RGB_384", "webp_RGB_384", "progressive_jpeg":
		default:
			continue
		}
		data, err := base64.StdEncoding.DecodeString(example.Data)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = render(context.Background(), data, example.Size); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 20; i++ {
			start := time.Now()
			output, mime, err := render(context.Background(), data, example.Size)
			duration := time.Since(start)
			if err != nil || len(output) == 0 || mime != "image/webp" {
				t.Fatal("synthetic renderer measurement failed")
			}
			result[example.Name] = append(result[example.Name], float64(duration.Nanoseconds())/1e6)
		}
	}
	if len(result) != 4 {
		t.Fatal("synthetic measurement corpus changed")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}
