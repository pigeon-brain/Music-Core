package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestArtworkNativeHelperChild(t *testing.T) {
	mode := os.Getenv("MUSIC_GO_ARTWORK_NATIVE_HELPER")
	if mode == "" {
		return
	}
	if mode == "block_before_input" {
		response, err := http.Get(os.Getenv("MUSIC_GO_ARTWORK_HELPER_READY"))
		if err == nil {
			response.Body.Close()
		}
		os.Exit(0)
	}
	var header [52]byte
	if _, err := io.ReadFull(os.Stdin, header[:]); err != nil {
		os.Exit(2)
	}
	length := binary.BigEndian.Uint32(header[8:12])
	if length > 32<<20 {
		os.Exit(2)
	}
	if _, err := io.CopyN(io.Discard, os.Stdin, int64(length)); err != nil {
		os.Exit(2)
	}
	if mode == "block" {
		response, err := http.Get(os.Getenv("MUSIC_GO_ARTWORK_HELPER_READY"))
		if err == nil {
			response.Body.Close()
		}
		os.Exit(0)
	}
	var response [8]byte
	binary.BigEndian.PutUint32(response[:4], 1)
	switch mode {
	case "oversize":
		binary.BigEndian.PutUint32(response[4:], 8<<20+1)
	case "invalid_status":
		binary.BigEndian.PutUint32(response[:4], 3)
	case "empty_success":
	case "truncated":
		binary.BigEndian.PutUint32(response[4:], 4)
	default:
		os.Exit(2)
	}
	os.Stdout.Write(response[:])
	if mode == "truncated" {
		os.Stdout.Write([]byte{1, 2})
	}
	os.Exit(0)
}

func nativeHelperExecutable(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("isolated helper process lifecycle gate runs on Linux")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	path := filepath.Join(t.TempDir(), "native-helper.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec "+quote(executable)+" -test.run '^TestArtworkNativeHelperChild$'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestArtworkNativeProtocolFailure(t *testing.T) {
	for _, mode := range []string{"oversize", "invalid_status", "empty_success", "truncated"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MUSIC_GO_ARTWORK_NATIVE_HELPER", mode)
			w := &artworkNativeWorker{ctx: context.Background(), binary: nativeHelperExecutable(t)}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := w.render(ctx, []byte("synthetic"), "image/png", 0, 1, 1, 1, nil)
			if err != errArtworkRender || w.command != nil || w.count != 0 {
				t.Fatal("invalid response retained a worker or escaped output bounds", err)
			}
		})
	}
}

func TestArtworkNativeCancellationAndClose(t *testing.T) {
	for _, mode := range []string{"caller_cancel", "owner_close", "blocked_input_cancel"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MUSIC_GO_ARTWORK_NATIVE_HELPER", "block")
			if mode == "blocked_input_cancel" {
				t.Setenv("MUSIC_GO_ARTWORK_NATIVE_HELPER", "block_before_input")
			}
			ready, stopped := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(ready)
				<-r.Context().Done()
				close(stopped)
			}))
			defer server.Close()
			t.Setenv("MUSIC_GO_ARTWORK_HELPER_READY", server.URL)
			r := newArtworkNativeRenderer(nativeHelperExecutable(t))
			defer r.close()
			var data []byte
			for _, example := range artworkRenderCases(t) {
				if example.Name == "png_RGB_384" {
					data, _ = base64.StdEncoding.DecodeString(example.Data)
					break
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				if mode == "blocked_input_cancel" {
					worker := <-r.available
					defer func() { r.available <- worker }()
					_, err := worker.render(ctx, make([]byte, 32<<20), "image/png", 0, 1, 1, 1, nil)
					done <- err
				} else {
					_, _, err := r.resize(ctx, data, 384)
					done <- err
				}
			}()
			select {
			case <-ready:
			case <-time.After(5 * time.Second):
				t.Fatal("native exchange did not reach readiness")
			}
			if mode != "owner_close" {
				cancel()
			} else {
				r.close()
			}
			select {
			case err := <-done:
				if err != context.Canceled {
					t.Fatal("active native exchange did not return cancellation", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("native exchange did not finish")
			}
			select {
			case <-stopped:
			case <-time.After(5 * time.Second):
				t.Fatal("native child survived cancellation")
			}
			for _, w := range r.workers {
				w.mu.Lock()
				live := w.command != nil
				w.mu.Unlock()
				if live {
					t.Fatal("cancelled exchange retained its process")
				}
			}
		})
	}
}

func TestArtworkNativeRuntimeShutdown(t *testing.T) {
	t.Setenv("MUSIC_GO_ARTWORK_NATIVE_HELPER", "block")
	ready, stopped := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(ready)
		<-r.Context().Done()
		close(stopped)
	}))
	defer server.Close()
	t.Setenv("MUSIC_GO_ARTWORK_HELPER_READY", server.URL)
	r := newNativeArtworkRuntime("", 0, nativeHelperExecutable(t))
	defer r.close()
	var source []byte
	for _, example := range artworkRenderCases(t) {
		if example.Name == "png_RGB_384" {
			source, _ = base64.StdEncoding.DecodeString(example.Data)
			break
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.get(context.Background(), "synthetic", 384, 0, func(context.Context) (artworkBytes, error) { return artworkBytes{data: source, mime: "image/png"}, nil })
		done <- err
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("owned renderer never reached native exchange")
	}
	r.close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("closed artwork runtime returned a successful active render")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("closed runtime retained an active request")
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("runtime shutdown did not reap owned native helper")
	}
}

func TestArtworkNativeWorkerLifetime(t *testing.T) {
	binary := os.Getenv("MUSIC_GO_ARTWORK_NATIVE_WORKER")
	if binary == "" {
		t.Skip("requires explicitly built native artwork worker")
	}
	var data []byte
	for _, example := range artworkRenderCases(t) {
		if example.Name == "png_RGB_384" {
			data, _ = base64.StdEncoding.DecodeString(example.Data)
			break
		}
	}
	if len(data) == 0 {
		t.Fatal("synthetic PNG fixture missing")
	}
	w := &artworkNativeWorker{ctx: context.Background(), binary: binary}
	defer func() { w.mu.Lock(); w.stop(); w.mu.Unlock() }()
	render := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		value, err := w.render(ctx, data, "image/png", 0, 384, 192, 1, nil)
		if err != nil || artworkImageType(value) != "image/webp" {
			t.Fatal("actual native worker render failed", err)
		}
	}
	render()
	first := w.command
	render()
	if w.command != first || w.count != 2 {
		t.Fatal("consecutive images restarted the worker")
	}
	for i := 2; i < 32; i++ {
		render()
	}
	if w.command != nil || w.count != 0 || first.ProcessState == nil {
		t.Fatal("32-image recycling did not kill and wait for worker")
	}
	render()
	if w.command == nil || w.command.Process.Pid == first.Process.Pid {
		t.Fatal("next image did not replace the recycled worker")
	}
	second := w.command
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(7 * time.Second)
	defer deadline.Stop()
	for {
		w.mu.Lock()
		idle := w.command == nil
		w.mu.Unlock()
		if idle {
			if second.ProcessState == nil {
				t.Fatal("idle worker was not waited for")
			}
			break
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("native decoder remained alive after five idle seconds")
		}
	}
}
