package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/image/webp"
)

// Generate without allocating a full image in the test.
type largeJPEGTestImage struct{ width, height int }

func (img largeJPEGTestImage) Bounds() image.Rectangle {
	return image.Rect(0, 0, img.width, img.height)
}
func (img largeJPEGTestImage) ColorModel() color.Model { return color.GrayModel }
func (img largeJPEGTestImage) At(x, y int) color.Color {
	return color.Gray{Y: uint8((x/35 + y/50) % 255)}
}

func TestArtworkLargeJPEGStrictDecodeAndFolderFallback(t *testing.T) {
	if _, err := artworkJPEGProcessLimit(); err != nil {
		t.Skip("requires Linux prlimit")
	}
	ffmpeg := os.Getenv("MUSIC_GO_ARTWORK_TEST_FFMPEG")
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	if _, err := exec.LookPath(ffmpeg); err != nil {
		t.Skip("requires FFmpeg with libwebp")
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, largeJPEGTestImage{10000, 12000}, nil); err != nil {
		t.Fatal(err)
	}
	original := encoded.Bytes()
	truncated := append(bytes.Clone(original[:len(original)/2]), 0xff, 0xd9)
	if !artworkLargeJPEG(truncated, 10000, 12000) {
		t.Fatal("test requires a structural match with truncated entropy")
	}
	for _, input := range [][]byte{original[:len(original)-2], append(bytes.Clone(original), 0)} {
		if artworkLargeJPEG(input, 10000, 12000) {
			t.Fatal("invalid EOI or trailing bytes accepted")
		}
	}
	if err := validateOriginalArtwork(original); err != nil {
		t.Fatal(err)
	}
	render := func(ctx context.Context, data []byte, size int) ([]byte, string, error) {
		return artworkResizeWithBinary(ctx, ffmpeg, data, size)
	}
	ctx := context.Background()
	if output, _, _ := render(ctx, truncated, 960); len(output) != 0 {
		t.Fatal("incomplete entropy produced a thumbnail")
	}
	asset, folder := artworkLocalFixture(t, true, []byte("synthetic audio"))
	artworkLocalWrite(t, filepath.Join(folder, "front.jpg"), truncated)
	artworkLocalWrite(t, filepath.Join(folder, "cover.jpg"), original)
	local := artworkLocalOpen(t, asset, false, 0)
	defer local.close()
	selected, err := local.loadWithRenderer(ctx, render)
	if err != nil || selected.mime != "image/jpeg" || !bytes.Equal(selected.data, original) {
		t.Fatal("bad priority candidate masked exact original fallback")
	}
	for _, size := range []int{384, 960} {
		output, mime, err := render(ctx, selected.data, size)
		dim, readErr := webp.DecodeConfig(bytes.NewReader(output))
		if err != nil || mime != "image/webp" || readErr != nil || dim.Width != (size*5+3)/6 || dim.Height != size {
			t.Fatalf("thumbnail size %d failed: %v / %v", size, err, readErr)
		}
	}
}

func TestArtworkLargeJPEGProfileLimits(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height uint64
		accepted      bool
	}{
		{"maximum area", 10000, 12000, true},
		{"maximum side", 9000, 13000, true},
		{"excess area", 10001, 12000, false},
		{"excess side", 3000, 13001, false},
		{"zero height", 10000, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header := []byte{255, 216, 255, 192, 0, 11, 8, 0, 0, 0, 0, 1, 1, 17, 0,
				255, 218, 0, 8, 1, 1, 0, 0, 63, 0, 27, 255, 0, 55, 255, 217}
			binary.BigEndian.PutUint16(header[7:], uint16(tc.height))
			binary.BigEndian.PutUint16(header[9:], uint16(tc.width))
			if accepted := artworkLargeJPEG(header, tc.width, tc.height); accepted != tc.accepted {
				t.Fatalf("admitted %dx%d: %t, want %t", tc.width, tc.height, accepted, tc.accepted)
			}
		})
	}
}
