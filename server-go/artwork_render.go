package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

var errArtworkRender = errors.New("artwork renderer failed")

const artworkDecodeBudgetLimit int64 = 96 << 20

// Match Python's pixel-weighted admission budget. This controls concurrency;
// it is not a hard bound on FFmpeg's native allocations or process RSS.
type artworkDecodeBudget struct {
	mu      sync.Mutex
	used    int64
	changed chan struct{}
}

var artworkRendererBudget = &artworkDecodeBudget{changed: make(chan struct{})}

func (budget *artworkDecodeBudget) reserve(ctx context.Context, estimate int64) (func(), error) {
	weight := min(artworkDecodeBudgetLimit, max(int64(0), estimate))
	for {
		budget.mu.Lock()
		if err := ctx.Err(); err != nil {
			budget.mu.Unlock()
			return nil, err
		}
		if budget.used <= artworkDecodeBudgetLimit-weight {
			budget.used += weight
			budget.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					budget.mu.Lock()
					budget.used -= weight
					close(budget.changed)
					budget.changed = make(chan struct{})
					budget.mu.Unlock()
				})
			}, nil
		}
		changed := budget.changed
		budget.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		}
	}
}

type artworkRenderOutput struct {
	bytes.Buffer
	cancel   context.CancelFunc
	limitHit bool
}

func (output *artworkRenderOutput) Write(data []byte) (int, error) {
	if len(data) > (8<<20)-output.Len() {
		output.limitHit = true
		output.cancel()
		return 0, errArtworkRender
	}
	return output.Buffer.Write(data)
}

func artworkResize(ctx context.Context, data []byte, size int) ([]byte, string, error) {
	return artworkResizeWithBinary(ctx, "ffmpeg", data, size)
}

// Root supplies the existing configured executable and owns the two-worker
// admission gate. Every call owns one isolated process, bounded input/output,
// cancellation, and a 30-second deadline; no decoded pixels enter Go's heap.
func artworkResizeWithBinary(parent context.Context, binary string, data []byte, size int) ([]byte, string, error) {
	return artworkResizeUsing(parent, data, size, func(ctx context.Context, cancel context.CancelFunc, input []byte, mime string, lowres, width, height, orientation int, canvas *artworkRenderCanvas) ([]byte, error) {
		return artworkRenderProcess(ctx, cancel, binary, input, mime, lowres, width, height, orientation, canvas)
	})
}

type artworkRenderFunc func(context.Context, context.CancelFunc, []byte, string, int, int, int, int, *artworkRenderCanvas) ([]byte, error)

// Header, orientation, first-frame and admission contracts are shared by both
// isolated CLI rendering and the explicitly owned recyclable native workers.
func artworkResizeUsing(parent context.Context, data []byte, size int, render artworkRenderFunc) ([]byte, string, error) {
	if err := parent.Err(); err != nil {
		return nil, "", err
	}
	if size != 384 && size != 960 {
		return nil, "", errors.New("unsupported artwork thumbnail size")
	}
	if len(data) > artworkOriginalMaxBytes {
		return nil, "", errArtworkRender
	}
	mime := artworkImageType(data)
	var width, height uint64
	var err error
	switch mime {
	case "image/jpeg":
		width, height, err = artworkJPEGHeader(data)
	case "image/png":
		width, height, err = artworkPNGHeader(data)
	case "image/webp":
		width, height, err = artworkWebPHeader(data)
	default:
		return nil, "", nil
	}
	if err != nil || width == 0 || height == 0 {
		return nil, "", nil
	}
	maxPixels := uint64(20_000_000)
	if mime == "image/jpeg" {
		maxPixels = 160_000_000
	}
	if width > maxPixels/height {
		return nil, "", nil
	}
	large := mime == "image/jpeg" && width > artworkOriginalMaxPixels/height && artworkLargeJPEG(data, width, height)
	lowres := 0
	if mime == "image/jpeg" {
		for candidate := 1; candidate <= 3; candidate++ {
			if width>>candidate >= uint64(size) && height>>candidate >= uint64(size) {
				lowres = candidate
			}
		}
	}
	reducedWidth := (width + (1 << lowres) - 1) >> lowres
	reducedHeight := (height + (1 << lowres) - 1) >> lowres
	if reducedWidth > 20_000_000/reducedHeight {
		return nil, "", nil // Pillow's post-draft decoded-pixel gate.
	}
	w, h := artworkThumbnailSize(int(reducedWidth), int(reducedHeight), size)
	orientation := artworkOrientation(data, mime)
	deadline := 30 * time.Second
	estimate := int64(reducedWidth*reducedHeight*8) + int64(size*size*12)
	if large {
		deadline = 12 * time.Second
		estimate = artworkDecodeBudgetLimit // One large decode at a time.
	}
	ctx, cancel := context.WithTimeout(parent, deadline)
	defer cancel()
	release, err := artworkRendererBudget.reserve(ctx, estimate)
	if err != nil {
		return nil, "", err
	}
	defer func() { release() }()
	input, canvas, err := artworkFirstWebPFrame(data)
	if err != nil {
		return nil, "", nil
	}
	result, err := render(ctx, cancel, input, mime, lowres, w, h, orientation, canvas)
	var decoderExit *exec.ExitError
	decodeFailure := errors.Is(err, errArtworkDecode) || errors.As(err, &decoderExit)
	if decodeFailure && ctx.Err() == nil && mime == "image/jpeg" && lowres > 0 && width <= 20_000_000/height {
		// FFmpeg explicitly rejects lowres for lossless/weird-subsampling
		// JPEG. A full decoder retry is safe only below the same 20MP gate.
		release()
		fullRelease, reserveErr := artworkRendererBudget.reserve(ctx, int64(width*height*8)+int64(size*size*12))
		if reserveErr != nil {
			return nil, "", reserveErr
		}
		release = fullRelease
		result, err = render(ctx, cancel, input, mime, 0, w, h, orientation, canvas)
	}
	if err != nil {
		if parent.Err() != nil {
			return nil, "", parent.Err()
		}
		if errors.Is(err, errArtworkRender) {
			return nil, "", errArtworkRender
		}
		if errors.Is(err, errArtworkDecode) {
			return nil, "", nil
		}
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		// Pillow returns None for unreadable pixel data. Process startup and
		// configured-executable failures remain explicit native failures.
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, "", nil
		}
		return nil, "", errArtworkRender
	}
	// The framed worker reports unreadable pixel data as an empty result,
	// matching Pillow's None. The CLI renderer already converts empty stdout
	// into an explicit process failure before reaching this shared boundary.
	if len(result) == 0 {
		return nil, "", nil
	}
	if artworkImageType(result) != "image/webp" || validateOriginalArtwork(result) != nil {
		return nil, "", errArtworkRender
	}
	return result, "image/webp", nil
}

func artworkThumbnailSize(width, height, size int) (int, int) {
	if width <= size && height <= size {
		return width, height
	}
	aspect := float64(width) / float64(height)
	if aspect <= 1 {
		value := float64(size) * aspect
		floor, ceil := max(1, int(math.Floor(value))), max(1, int(math.Ceil(value)))
		if math.Abs(aspect-float64(floor)/float64(size)) <= math.Abs(aspect-float64(ceil)/float64(size)) {
			return floor, size
		}
		return ceil, size
	}
	value := float64(size) / aspect
	floor, ceil := max(1, int(math.Floor(value))), max(1, int(math.Ceil(value)))
	if math.Abs(aspect-float64(size)/float64(floor)) <= math.Abs(aspect-float64(size)/float64(ceil)) {
		return size, floor
	}
	return size, ceil
}

func artworkRenderProcess(ctx context.Context, cancel context.CancelFunc, binary string, input []byte, mime string, lowres, width, height, orientation int, canvas *artworkRenderCanvas) ([]byte, error) {
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-threads", "1", "-filter_threads", "1", "-filter_complex_threads", "1",
		"-max_alloc", "536870912", "-protocol_whitelist", "pipe", "-noautorotate"}
	if mime == "image/jpeg" && lowres > 0 {
		args = append(args, "-lowres", strconv.Itoa(lowres))
	}
	limit := ""
	if mime == "image/jpeg" && artworkSupportedLargeJPEG(input) {
		var err error
		limit, err = artworkJPEGProcessLimit()
		if err != nil {
			return nil, err
		}
		if lowres == 0 {
			return nil, errArtworkDecode
		}
		args = append(args, "-xerror", "-err_detect", "explode", "-max_error_rate", "0", "-f", "mjpeg")
	}
	args = append(args, "-i", "pipe:0")
	filter := fmt.Sprintf("scale=%d:%d:flags=lanczos,format=bgra", width, height)
	switch orientation {
	case 2:
		filter += ",hflip"
	case 3:
		filter += ",hflip,vflip"
	case 4:
		filter += ",vflip"
	case 5:
		filter += ",transpose=clock,hflip"
	case 6:
		filter += ",transpose=clock"
	case 7:
		filter += ",transpose=clock,vflip"
	case 8:
		filter += ",transpose=cclock"
	}
	if canvas != nil {
		alpha := "1"
		if canvas.alpha {
			alpha = "0"
		}
		merged := fmt.Sprintf("color=c=black@%s:s=%dx%d:r=1,format=bgra[background];[0:v]format=bgra[frame];[background][frame]overlay=x=%d:y=%d:format=auto:shortest=1,%s[out]",
			alpha, canvas.width, canvas.height, canvas.x, canvas.y, filter)
		args = append(args, "-filter_complex", merged, "-map", "[out]")
	} else {
		args = append(args, "-vf", filter)
	}
	args = append(args, "-frames:v", "1", "-an", "-sn", "-dn", "-c:v", "libwebp", "-quality", "82", "-compression_level", "3", "-pix_fmt", "bgra", "-threads", "1", "-f", "webp", "pipe:1")
	if limit != "" {
		args = append([]string{"--as=536870912", "--cpu=8", "--", binary}, args...)
		binary = limit
	}
	command := exec.CommandContext(ctx, binary, args...)
	transcodeProcess(command, nil)
	command.Stdin = bytes.NewReader(input)
	command.Stderr = io.Discard
	command.WaitDelay = time.Second
	output := &artworkRenderOutput{cancel: cancel}
	command.Stdout = output
	if err := command.Run(); err != nil {
		if output.limitHit {
			return nil, errArtworkRender
		}
		return nil, err
	}
	if output.Len() == 0 {
		return nil, errArtworkRender
	}
	return output.Bytes(), nil
}

type artworkRenderCanvas struct {
	width, height, x, y int
	alpha               bool
}

func artworkFirstWebPFrame(data []byte) ([]byte, *artworkRenderCanvas, error) {
	if artworkImageType(data) != "image/webp" {
		return data, nil, nil
	}
	end := int(binary.LittleEndian.Uint32(data[4:8])) + 8
	if end > len(data) || end < 12 {
		return nil, nil, errArtworkRender
	}
	var canvas *artworkRenderCanvas
	for position := 12; position+8 <= end; {
		kind := string(data[position : position+4])
		length := int(binary.LittleEndian.Uint32(data[position+4:]))
		position += 8
		if length > end-position {
			return nil, nil, errArtworkRender
		}
		payload := data[position : position+length]
		if kind == "VP8X" && length == 10 && payload[0]&2 != 0 {
			canvas = &artworkRenderCanvas{width: artworkLE24(payload[4:]) + 1, height: artworkLE24(payload[7:]) + 1, alpha: payload[0]&16 != 0}
		}
		if kind == "ANMF" && canvas != nil {
			if length < 16 || payload[15]&0xfc != 0 {
				return nil, nil, errArtworkRender
			}
			canvas.x, canvas.y = artworkLE24(payload)*2, artworkLE24(payload[3:])*2
			width, height := artworkLE24(payload[6:])+1, artworkLE24(payload[9:])+1
			if canvas.x+width > canvas.width || canvas.y+height > canvas.height {
				return nil, nil, errArtworkRender
			}
			frame := make([]byte, 30+length-16)
			copy(frame, "RIFF")
			binary.LittleEndian.PutUint32(frame[4:], uint32(len(frame)-8))
			copy(frame[8:], "WEBPVP8X")
			binary.LittleEndian.PutUint32(frame[16:], 10)
			if canvas.alpha {
				frame[20] = 16
			}
			for i := range 3 {
				frame[24+i], frame[27+i] = byte((width-1)>>(8*i)), byte((height-1)>>(8*i))
			}
			copy(frame[30:], payload[16:])
			return frame, canvas, nil
		}
		position += length + (length & 1)
	}
	if canvas != nil {
		return nil, nil, errArtworkRender
	}
	return data, nil, nil
}

func artworkTIFFOrientation(data []byte) int {
	data = bytes.TrimPrefix(data, []byte("Exif\x00\x00"))
	if len(data) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(data[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	if order.Uint16(data[2:]) != 42 {
		return 1
	}
	position := uint64(order.Uint32(data[4:]))
	if position+2 > uint64(len(data)) {
		return 1
	}
	count := int(order.Uint16(data[position:]))
	position += 2
	for i := 0; i < count && position+12 <= uint64(len(data)); i++ {
		entry := data[position : position+12]
		if order.Uint16(entry) == 274 && order.Uint16(entry[2:]) == 3 && order.Uint32(entry[4:]) == 1 {
			value := int(order.Uint16(entry[8:]))
			if value >= 1 && value <= 8 {
				return value
			}
		}
		position += 12
	}
	return 1
}

func artworkOrientation(data []byte, mime string) int {
	if mime == "image/jpeg" {
		for position := 2; position+4 <= len(data); {
			if data[position] != 255 || data[position+1] == 0xda {
				break
			}
			marker := data[position+1]
			length := int(binary.BigEndian.Uint16(data[position+2:]))
			if length < 2 || length > len(data)-position-2 {
				break
			}
			if marker == 0xe1 && bytes.HasPrefix(data[position+4:position+2+length], []byte("Exif\x00\x00")) {
				return artworkTIFFOrientation(data[position+4 : position+2+length])
			}
			position += length + 2
		}
	} else if mime == "image/png" || mime == "image/webp" {
		position, order := 8, binary.ByteOrder(binary.BigEndian)
		if mime == "image/webp" {
			position, order = 12, binary.LittleEndian
		}
		for position+8 <= len(data) {
			length := int(order.Uint32(data[position:]))
			kind := string(data[position+4 : position+8])
			position += 8
			if mime == "image/webp" {
				kind = string(data[position-8 : position-4])
				length = int(order.Uint32(data[position-4:]))
			}
			if length > len(data)-position {
				break
			}
			if strings.EqualFold(kind, "exif") {
				return artworkTIFFOrientation(data[position : position+length])
			}
			position += length
			if mime == "image/png" {
				position += 4
			} else {
				position += length & 1
			}
		}
	}
	return 1
}
