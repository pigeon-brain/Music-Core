package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os/exec"
	"sync"
	"time"
)

var errArtworkDecode = errors.New("native artwork cannot decode image")

// Native decoder allocations remain in two separate processes. The owner must
// explicitly close this renderer; it is not enabled by the catalog pilot.
type artworkNativeRenderer struct {
	ctx       context.Context
	cancel    context.CancelFunc
	available chan *artworkNativeWorker
	workers   []*artworkNativeWorker
	once      sync.Once
}

type artworkNativeWorker struct {
	mu         sync.Mutex
	ctx        context.Context
	binary     string
	command    *exec.Cmd
	input      io.WriteCloser
	output     io.ReadCloser
	idle       *time.Timer
	generation uint64
	count      int
}

func newArtworkNativeRenderer(binary string) *artworkNativeRenderer {
	ctx, cancel := context.WithCancel(context.Background())
	r := &artworkNativeRenderer{ctx: ctx, cancel: cancel, available: make(chan *artworkNativeWorker, 2)}
	for range 2 {
		w := &artworkNativeWorker{ctx: ctx, binary: binary}
		r.workers = append(r.workers, w)
		r.available <- w
	}
	return r
}

func newNativeArtworkRuntime(directory string, limit int64, binary string) *artworkRuntime {
	renderer := newArtworkNativeRenderer(binary)
	r := newArtworkRuntime(directory, limit, renderer.resize)
	r.renderClose = renderer.close
	return r
}

func (r *artworkNativeRenderer) close() {
	r.once.Do(func() {
		r.cancel()
		for _, w := range r.workers {
			w.mu.Lock()
			w.stop()
			w.mu.Unlock()
		}
	})
}

func (r *artworkNativeRenderer) resize(parent context.Context, data []byte, size int) ([]byte, string, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	if r.ctx.Err() != nil {
		return nil, "", context.Canceled
	}
	return artworkResizeUsing(ctx, data, size, func(ctx context.Context, _ context.CancelFunc, input []byte, mime string, lowres, width, height, orientation int, canvas *artworkRenderCanvas) ([]byte, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case worker := <-r.available:
			defer func() { r.available <- worker }()
			return worker.render(ctx, input, mime, lowres, width, height, orientation, canvas)
		}
	})
}

// Called while holding the worker lock, including from an idle timer. Closing
// pipes plus killing and waiting also releases a blocked exchange goroutine.
func (w *artworkNativeWorker) stop() {
	if w.idle != nil {
		w.idle.Stop()
		w.idle = nil
	}
	if w.command == nil {
		return
	}
	w.input.Close()
	w.output.Close()
	if w.command.Cancel != nil {
		_ = w.command.Cancel()
	} else {
		_ = w.command.Process.Kill()
	}
	_ = w.command.Wait()
	w.command, w.input, w.output = nil, nil, nil
	w.count = 0
}

func (w *artworkNativeWorker) start() error {
	command := exec.CommandContext(w.ctx, w.binary)
	transcodeProcess(command, nil)
	command.Stderr = io.Discard
	input, err := command.StdinPipe()
	if err != nil {
		return errArtworkRender
	}
	output, err := command.StdoutPipe()
	if err != nil {
		input.Close()
		return errArtworkRender
	}
	if err = command.Start(); err != nil {
		input.Close()
		output.Close()
		return errArtworkRender
	}
	w.command, w.input, w.output = command, input, output
	return nil
}

func (w *artworkNativeWorker) render(ctx context.Context, input []byte, mime string, lowres, width, height, orientation int, canvas *artworkRenderCanvas) ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.generation++
	if w.idle != nil {
		w.idle.Stop()
		w.idle = nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := w.ctx.Err(); err != nil {
		return nil, err
	}
	if w.command == nil {
		if err := w.start(); err != nil {
			return nil, err
		}
	}
	codec := uint32(3)
	if mime == "image/jpeg" {
		codec = 1
	} else if mime == "image/png" {
		codec = 2
	}
	values := [13]uint32{0x4d434152, 1, uint32(len(input)), codec, uint32(lowres), uint32(width), uint32(height), uint32(orientation)}
	if canvas != nil {
		values[8], values[9], values[10], values[11] = uint32(canvas.width), uint32(canvas.height), uint32(canvas.x), uint32(canvas.y)
		if canvas.alpha {
			values[12] = 1
		}
	}
	var header [52]byte
	for i, v := range values {
		binary.BigEndian.PutUint32(header[i*4:], v)
	}
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	writer, reader := w.input, w.output
	go func() {
		if _, err := io.Copy(writer, io.MultiReader(bytes.NewReader(header[:]), bytes.NewReader(input))); err != nil {
			done <- result{err: errArtworkRender}
			return
		}
		var response [8]byte
		if _, err := io.ReadFull(reader, response[:]); err != nil {
			done <- result{err: errArtworkRender}
			return
		}
		status, length := binary.BigEndian.Uint32(response[:4]), binary.BigEndian.Uint32(response[4:])
		if status > 2 || length > 8<<20 || (status != 1 && length != 0) || (status == 1 && length == 0) {
			done <- result{err: errArtworkRender}
			return
		}
		if status == 2 {
			done <- result{err: errArtworkDecode}
			return
		}
		data := make([]byte, int(length))
		if _, err := io.ReadFull(reader, data); err != nil {
			done <- result{err: errArtworkRender}
			return
		}
		done <- result{data: data}
	}()
	var value result
	select {
	case <-ctx.Done():
		w.stop()
		<-done
		return nil, ctx.Err()
	case value = <-done:
	}
	if err := ctx.Err(); err != nil {
		w.stop()
		return nil, err
	}
	if value.err != nil && !errors.Is(value.err, errArtworkDecode) {
		w.stop()
		return nil, value.err
	}
	w.count++
	if w.count >= 32 {
		w.stop()
	} else {
		generation := w.generation
		w.idle = time.AfterFunc(5*time.Second, func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.generation == generation {
				w.stop()
			}
		})
	}
	return value.data, value.err
}
