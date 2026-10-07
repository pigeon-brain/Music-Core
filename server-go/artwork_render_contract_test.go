package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"image/color"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/image/webp"
)

//go:embed artwork_render_fixture.json.gz
var artworkRenderFixture []byte

type artworkRenderCase struct {
	Name, Data, Pixels, Mime         string
	InputSHA256                      string `json:"input_sha256"`
	OutputWebP                       string `json:"output_webp"`
	Size, Width, Height, Orientation int
	None                             bool
}

func artworkRenderCases(t *testing.T) []artworkRenderCase {
	t.Helper()
	reader, err := gzip.NewReader(bytes.NewReader(artworkRenderFixture))
	if err != nil {
		t.Fatal("invalid compressed actual Pillow render fixture")
	}
	defer reader.Close()
	const limit = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || len(raw) > limit {
		t.Fatal("actual Pillow render fixture exceeds limit or is corrupt")
	}
	var fixture struct{ Cases []artworkRenderCase }
	if tracksDecode(raw, &fixture) != nil {
		t.Fatal("invalid actual Pillow render JSON")
	}
	return fixture.Cases
}

func TestArtworkRenderOrientation(t *testing.T) {
	for _, test := range artworkRenderCases(t) {
		t.Run(test.Name, func(t *testing.T) {
			data, err := base64.StdEncoding.DecodeString(test.Data)
			if err != nil {
				t.Fatal("invalid synthetic image bytes")
			}
			if artworkOrientation(data, artworkImageType(data)) != test.Orientation {
				t.Error("EXIF orientation differs from actual Pillow")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := artworkResizeWithBinary(ctx, "not-started", []byte("synthetic"), 384); err != context.Canceled {
		t.Fatal("cancelled request was not rejected before process startup")
	}
}

type artworkAdmissionTestContext struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (ctx *artworkAdmissionTestContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

func TestArtworkRendererAdmission(t *testing.T) {
	budget := &artworkDecodeBudget{changed: make(chan struct{})}
	first, err := budget.reserve(context.Background(), artworkDecodeBudgetLimit/3)
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	second, err := budget.reserve(context.Background(), artworkDecodeBudgetLimit/3)
	if err != nil {
		t.Fatal(err)
	}
	defer second()
	if budget.used != artworkDecodeBudgetLimit*2/3 {
		t.Fatal("two small jobs did not share the pixel budget")
	}

	ctx, cancel := context.WithCancel(context.Background())
	waiting := make(chan struct{})
	queuedContext := &artworkAdmissionTestContext{Context: ctx, waiting: waiting}
	queued := make(chan error, 1)
	go func() {
		release, err := budget.reserve(queuedContext, artworkDecodeBudgetLimit*2)
		if release != nil {
			release()
		}
		queued <- err
	}()
	// Done is reached by reserve only once the capacity check has failed,
	// so cancellation below exercises an actual queued waiter.
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("large job did not wait for the existing small reservations")
	}
	cancel()
	select {
	case err := <-queued:
		if err != context.Canceled || budget.used != artworkDecodeBudgetLimit*2/3 {
			t.Fatal("cancelled queued large job changed budget reservations")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued renderer did not respond to context cancellation")
	}
	first()
	second()
	large, err := budget.reserve(context.Background(), artworkDecodeBudgetLimit*2)
	if err != nil || budget.used != artworkDecodeBudgetLimit {
		t.Fatal("large image did not reserve the whole budget")
	}
	defer large()

	blocked, admitted := make(chan struct{}), make(chan func(), 1)
	blockedContext := &artworkAdmissionTestContext{Context: context.Background(), waiting: blocked}
	go func() {
		release, err := budget.reserve(blockedContext, 1)
		if err == nil {
			admitted <- release
		}
	}()
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("small job did not wait behind the full-budget large job")
	}
	select {
	case release := <-admitted:
		release()
		t.Fatal("another job entered while a large image held the budget")
	default:
	}
	// Concurrent duplicate release must return the weight once and wake waiters.
	var releases sync.WaitGroup
	for i := 0; i < 2; i++ {
		releases.Add(1)
		go func() { defer releases.Done(); large() }()
	}
	releases.Wait()
	select {
	case release := <-admitted:
		release()
	case <-time.After(5 * time.Second):
		t.Fatal("budget waiter did not wake after reservation release")
	}
	if budget.used != 0 {
		t.Fatal("completed and cancelled jobs retained budget weight")
	}
}

func TestArtworkRenderActualFFmpeg(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("actual isolated FFmpeg renderer requires a supported platform adapter")
	}
	binary := os.Getenv("MUSIC_GO_ARTWORK_TEST_FFMPEG")
	if binary == "" {
		binary = os.Getenv("MUSIC_GO_TRANSCODE_TEST_FFMPEG")
	}
	if binary == "" {
		binary = "ffmpeg"
	}
	resolved, err := exec.LookPath(binary)
	if err != nil {
		t.Skip("configured actual FFmpeg is unavailable")
	}
	checkArtworkRenderer(t, func(ctx context.Context, data []byte, size int) ([]byte, string, error) {
		return artworkResizeWithBinary(ctx, resolved, data, size)
	})
}

func TestArtworkRenderNativeWorker(t *testing.T) {
	binary := os.Getenv("MUSIC_GO_ARTWORK_NATIVE_WORKER")
	if binary == "" {
		t.Skip("requires explicitly built native artwork worker")
	}
	renderer := newArtworkNativeRenderer(binary)
	defer renderer.close()
	checkArtworkRenderer(t, renderer.resize)
}

func checkArtworkRenderer(t *testing.T, render func(context.Context, []byte, int) ([]byte, string, error)) {
	t.Helper()
	for _, test := range artworkRenderCases(t) {
		t.Run(test.Name, func(t *testing.T) {
			data, err := base64.StdEncoding.DecodeString(test.Data)
			if err != nil {
				t.Fatal("invalid synthetic image input")
			}
			before := sha256.Sum256(data)
			if hex.EncodeToString(before[:]) != test.InputSHA256 {
				t.Fatal("synthetic image bytes changed")
			}
			result, mime, err := render(context.Background(), data, test.Size)
			if err != nil {
				t.Fatal(err)
			}
			if test.None {
				if len(result) != 0 || mime != "" {
					t.Fatal("native renderer accepted unreadable actual Pillow pixels")
				}
				return
			}
			if len(result) == 0 || mime != test.Mime {
				t.Fatal("native renderer did not produce actual Pillow format")
			}
			decoded, err := webp.Decode(bytes.NewReader(result))
			if err != nil {
				t.Fatal("native output is not a readable WebP image")
			}
			if decoded.Bounds().Dx() != test.Width || decoded.Bounds().Dy() != test.Height {
				t.Fatalf("thumbnail dimensions %dx%d differ from actual Pillow %dx%d", decoded.Bounds().Dx(), decoded.Bounds().Dy(), test.Width, test.Height)
			}
			pillowPixels, err := base64.StdEncoding.DecodeString(test.Pixels)
			if err != nil || len(pillowPixels) != test.Width*test.Height*4 {
				t.Fatal("invalid synthetic Pillow pixels")
			}
			pillowWire, err := base64.StdEncoding.DecodeString(test.OutputWebP)
			if err != nil {
				t.Fatal("invalid actual Pillow WebP bytes")
			}
			expected, err := webp.Decode(bytes.NewReader(pillowWire))
			if err != nil || expected.Bounds().Dx() != test.Width || expected.Bounds().Dy() != test.Height {
				t.Fatal("actual Pillow output does not decode to its fixture dimensions")
			}
			// Decode both encoders' bytes with the same official decoder.
			// Comparing Go pixels directly with libwebp's fancy chroma
			// upsampling falsely rejected even the identical Pillow byte stream
			// (12..15 RGB RMS on the existing sharp-edge fixtures).
			var colorSquares, alphaSquares float64
			visible := 0
			for y := 0; y < test.Height; y++ {
				for x := 0; x < test.Width; x++ {
					pixel := color.NRGBAModel.Convert(decoded.At(x, y)).(color.NRGBA)
					oracle := color.NRGBAModel.Convert(expected.At(x, y)).(color.NRGBA)
					delta := float64(int(pixel.A) - int(oracle.A))
					alphaSquares += delta * delta
					// RGB underneath fully transparent pixels is unspecified after
					// lossy WebP; compare visible pixels and alpha independently.
					if oracle.A >= 32 {
						values := []uint8{oracle.R, oracle.G, oracle.B}
						for component, value := range []uint8{pixel.R, pixel.G, pixel.B} {
							d := float64(int(value) - int(values[component]))
							colorSquares += d * d
						}
						visible += 3
					}
				}
			}
			colorRMS := math.Sqrt(colorSquares / float64(max(1, visible)))
			alphaRMS := math.Sqrt(alphaSquares / float64(test.Width*test.Height))
			// Encoder bytes need not match. These absolute 0..255 limits cover
			// codec/resampler differences but reject flips, displaced frames,
			// wrong background, lost transparency and color-range regressions.
			if colorRMS > 12 || alphaRMS > 2 {
				t.Fatalf("decoded pixels differ from actual Pillow: visible RGB RMS %.3f, alpha RMS %.3f", colorRMS, alphaRMS)
			}
			if sha256.Sum256(data) != before {
				t.Error("renderer changed original image bytes")
			}
		})
	}
}

// The fake executable becomes this isolated test child, then blocks inside a
// loopback readiness request. Channels establish cancellation after startup;
// no guessed sleep, real metadata, or external network is involved.
func TestArtworkRendererChild(t *testing.T) {
	endpoint := os.Getenv("MUSIC_GO_ARTWORK_HELPER_READY")
	if endpoint == "" {
		return
	}
	response, err := http.Get(endpoint + "?pid=" + strconv.Itoa(os.Getpid()))
	if err == nil {
		response.Body.Close()
	}
	os.Exit(0)
}

func TestArtworkRendererCancellation(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("actual process-group cancellation gate runs on Linux")
	}
	ready, stopped := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pid, err := strconv.Atoi(r.URL.Query().Get("pid")); err != nil || pid <= 0 {
			t.Error("invalid synthetic child readiness")
		}
		close(ready)
		<-r.Context().Done()
		close(stopped)
	}))
	defer server.Close()
	t.Setenv("MUSIC_GO_ARTWORK_HELPER_READY", server.URL)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal("test executable unavailable")
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
	binary := filepath.Join(t.TempDir(), "synthetic-ffmpeg.sh")
	if os.WriteFile(binary, []byte("#!/bin/sh\nexec "+quote(executable)+" -test.run '^TestArtworkRendererChild$'\n"), 0700) != nil {
		t.Fatal("cannot create synthetic process wrapper")
	}
	var source []byte
	for _, test := range artworkRenderCases(t) {
		if !test.None {
			source, _ = base64.StdEncoding.DecodeString(test.Data)
			break
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, _, err := artworkResizeWithBinary(ctx, binary, source, 384); done <- err }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("synthetic producer exited before readiness: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("synthetic producer did not reach readiness")
	}
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatal("renderer cancellation did not return caller context error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled renderer did not finish process wait")
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled producer retained its readiness connection")
	}
}
