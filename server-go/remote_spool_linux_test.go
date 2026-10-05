//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var remoteSpoolTestName = strings.Repeat("a", 64) + ".source"

func remoteSpoolTestDirectory(t *testing.T) *os.File {
	t.Helper()
	directory, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal("open test directory failed")
	}
	t.Cleanup(func() { directory.Close() })
	return directory
}

func remoteSpoolTestSource(t *testing.T, handler http.HandlerFunc) *remoteMedia {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &remoteMedia{base: server.URL, client: server.Client(), externalID: "public-fixture", codec: "M4A"}
}

func remoteSpoolTestAbsent(t *testing.T, directory *os.File) {
	t.Helper()
	entries, err := transcodeEntries(directory)
	if err != nil || len(entries) != 0 {
		t.Fatal("failed download left a temporary file")
	}
}

func TestRemoteSpoolSuccess(t *testing.T) {
	for _, c := range []struct {
		name             string
		size             int
		chunked, unknown bool
	}{
		{"empty", 0, false, true},
		{"exact_limit", 19, false, false},
		{"chunked_known_size", 19, true, false},
		{"chunked_unknown_size", 130 << 10, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			payload := bytes.Repeat([]byte{0x5a}, c.size)
			source := remoteSpoolTestSource(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "audio/mp4")
				if c.chunked {
					w.(http.Flusher).Flush()
				} else {
					w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				}
				_, _ = w.Write(payload)
			})
			if !c.unknown {
				source.size = int64(c.size)
			}
			directory := remoteSpoolTestDirectory(t)
			calls := 0
			file, err := source.materialize(context.Background(), directory, remoteSpoolTestName, max(1, int64(c.size)), func(dir *os.File) (uint64, error) {
				if dir != directory {
					t.Error("free-space check used another directory")
				}
				calls++
				return remoteSpoolReserve, nil
			})
			if err != nil || file == nil {
				t.Fatal("successful download failed")
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
				t.Fatal("temporary file is not a private regular file")
			}
			data, err := io.ReadAll(file)
			if err != nil || !bytes.Equal(data, payload) {
				t.Fatal("successful descriptor is closed or not rewound")
			}
			if calls < (c.size+(64<<10)-1)/(64<<10) {
				t.Fatal("free space was not checked for every copied block")
			}
			if err := transcodeUnlink(directory, remoteSpoolTestName); err != nil {
				t.Fatal("producer cannot remove successful temporary file")
			}
		})
	}
}

func TestRemoteSpoolPreflight(t *testing.T) {
	var calls atomic.Int32
	source := remoteSpoolTestSource(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1) })
	directory := remoteSpoolTestDirectory(t)
	for _, name := range []string{"", "../" + remoteSpoolTestName, remoteSpoolTestName + ".source", strings.Repeat("A", 64) + ".source", strings.Repeat("a", 64) + ".audio", strings.Repeat("a", 64) + ".ready", remoteSpoolTestName + "\n"} {
		if file, err := source.materialize(context.Background(), directory, name, 10, nil); file != nil || !errors.Is(err, errRemoteSpoolInput) {
			t.Fatal("invalid temporary name accepted")
		}
	}
	for _, limit := range []int64{-1, 0} {
		if file, err := source.materialize(context.Background(), directory, remoteSpoolTestName, limit, nil); file != nil || !errors.Is(err, errRemoteSpoolInput) {
			t.Fatal("invalid storage limit accepted")
		}
	}
	source.size = 11
	if file, err := source.materialize(context.Background(), directory, remoteSpoolTestName, 10, nil); file != nil || !errors.Is(err, errRemoteSpoolBudget) {
		t.Fatal("known oversized source accepted")
	}
	source.size = 0
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if file, err := source.materialize(ctx, directory, remoteSpoolTestName, 10, nil); file != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled input accepted")
	}
	if calls.Load() != 0 {
		t.Fatal("preflight failure contacted the source")
	}
	remoteSpoolTestAbsent(t, directory)
}

func TestRemoteSpoolFailureCleanup(t *testing.T) {
	for _, c := range []struct {
		name    string
		limit   int64
		status  int
		mime    string
		length  int
		free    uint64
		freeErr bool
		want    error
	}{
		{"limit_exceeded", 3, 200, "audio/mp4", 4, remoteSpoolReserve, false, errRemoteSpoolBudget},
		{"reserve_low", 10, 200, "audio/mp4", 4, remoteSpoolReserve - 1, false, errRemoteSpoolBudget},
		{"disk_check_failed", 10, 200, "audio/mp4", 4, remoteSpoolReserve, true, errRemoteSpoolStorage},
		{"source_failed", 10, 503, "audio/mp4", 4, remoteSpoolReserve, false, nil},
		{"source_error_body", 10, 200, "text/html", 4, remoteSpoolReserve, false, nil},
		{"source_truncated", 10, 200, "audio/mp4", 8, remoteSpoolReserve, false, errRemoteMediaBody},
	} {
		t.Run(c.name, func(t *testing.T) {
			source := remoteSpoolTestSource(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", c.mime)
				w.Header().Set("Content-Length", strconv.Itoa(c.length))
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, "data")
			})
			directory := remoteSpoolTestDirectory(t)
			file, err := source.materialize(context.Background(), directory, remoteSpoolTestName, c.limit, func(*os.File) (uint64, error) {
				if c.freeErr {
					return 0, errors.New("synthetic disk check failure")
				}
				return c.free, nil
			})
			if file != nil || err == nil || c.want != nil && !errors.Is(err, c.want) {
				t.Fatal("failed download returned an unexpected result")
			}
			remoteSpoolTestAbsent(t, directory)
		})
	}
}

func TestRemoteSpoolReserveRechecked(t *testing.T) {
	payload := bytes.Repeat([]byte{0x5a}, 130<<10)
	source := remoteSpoolTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mp4")
		w.(http.Flusher).Flush()
		_, _ = w.Write(payload)
	})
	directory := remoteSpoolTestDirectory(t)
	calls := 0
	file, err := source.materialize(context.Background(), directory, remoteSpoolTestName, int64(len(payload)), func(*os.File) (uint64, error) {
		calls++
		if calls == 1 {
			return remoteSpoolReserve, nil
		}
		return remoteSpoolReserve - 1, nil
	})
	if file != nil || !errors.Is(err, errRemoteSpoolBudget) || calls != 2 {
		t.Fatal("a later reserve failure did not abort the download")
	}
	remoteSpoolTestAbsent(t, directory)
}

func TestRemoteSpoolCancel(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	var firstWrite sync.Once
	source := remoteSpoolTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		defer close(stopped)
		w.Header().Set("Content-Type", "audio/mp4")
		_, _ = io.WriteString(w, "data")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	directory := remoteSpoolTestDirectory(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		file, err := source.materialize(ctx, directory, remoteSpoolTestName, 100, func(*os.File) (uint64, error) {
			firstWrite.Do(func() { close(started) })
			return remoteSpoolReserve, nil
		})
		if file != nil {
			file.Close()
		}
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("download did not reach its first write")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("download cancellation was not preserved")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled download did not return")
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled source request stayed active")
	}
	remoteSpoolTestAbsent(t, directory)
}

func TestRemoteSpoolCollisionPreserved(t *testing.T) {
	for _, kind := range []string{"regular", "symlink", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int32
			source := remoteSpoolTestSource(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1) })
			directory := remoteSpoolTestDirectory(t)
			path := filepath.Join(directory.Name(), remoteSpoolTestName)
			target := filepath.Join(t.TempDir(), "retained")
			if err := os.WriteFile(target, []byte("retain existing bytes"), 0640); err != nil {
				t.Fatal("create collision target failed")
			}
			var err error
			switch kind {
			case "regular":
				err = os.WriteFile(path, []byte("retain existing bytes"), 0640)
			case "symlink":
				err = os.Symlink(target, path)
			case "hardlink":
				err = os.Link(target, path)
			}
			if err != nil {
				t.Fatal("create collision failed")
			}
			before, _ := os.Lstat(path)
			file, err := source.materialize(context.Background(), directory, remoteSpoolTestName, 100, nil)
			if file != nil || err == nil || calls.Load() != 0 {
				t.Fatal("existing temporary name was accepted")
			}
			after, err := os.Lstat(path)
			if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() {
				t.Fatal("collision inode or mode changed")
			}
			for _, retained := range []string{path, target} {
				data, err := os.ReadFile(retained)
				if err != nil || string(data) != "retain existing bytes" {
					t.Fatal("collision data changed")
				}
			}
		})
	}
}

func TestRemoteSpoolWriterDescriptorAndOverflow(t *testing.T) {
	directory := remoteSpoolTestDirectory(t)
	file, err := transcodeOpen(directory, remoteSpoolTestName, os.O_CREATE|os.O_EXCL|os.O_RDWR)
	if err != nil {
		t.Fatal("create test descriptor failed")
	}
	defer file.Close()
	w := &remoteSpoolWriter{ctx: context.Background(), file: file, directory: directory, limit: math.MaxInt64, written: math.MaxInt64 - 1, free: transcodeFree}
	if n, err := w.Write([]byte("xx")); n != 0 || !errors.Is(err, errRemoteSpoolBudget) {
		t.Fatal("overflow budget accepted")
	}
	if err := w.Close(); err != nil {
		t.Fatal("writer close failed")
	}
	if _, err := file.Write([]byte("still open")); err != nil {
		t.Fatal("writer close closed the producer descriptor")
	}
	if n, err := w.Write([]byte("x")); n != 0 || !errors.Is(err, errRemoteSpoolBudget) {
		t.Fatal("failed writer resumed after a budget error")
	}
}

func TestRemoteSpoolRenamedDirectory(t *testing.T) {
	parent := t.TempDir()
	original, moved := filepath.Join(parent, "original"), filepath.Join(parent, "moved")
	if err := os.Mkdir(original, 0700); err != nil {
		t.Fatal("create original directory failed")
	}
	directory, err := os.Open(original)
	if err != nil {
		t.Fatal("open original directory failed")
	}
	defer directory.Close()
	if os.Rename(original, moved) != nil || os.Mkdir(original, 0700) != nil {
		t.Fatal("replace directory path failed")
	}
	source := remoteSpoolTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mp4")
		_, _ = io.WriteString(w, "data")
	})
	file, err := source.materialize(context.Background(), directory, remoteSpoolTestName, 4, func(*os.File) (uint64, error) { return remoteSpoolReserve, nil })
	if err != nil || file == nil {
		t.Fatal("held directory download failed")
	}
	file.Close()
	if _, err := os.Stat(filepath.Join(moved, remoteSpoolTestName)); err != nil {
		t.Fatal("download did not use held directory descriptor")
	}
	if entries, err := os.ReadDir(original); err != nil || len(entries) != 0 {
		t.Fatal("download touched replacement directory")
	}
	transcodeUnlink(directory, remoteSpoolTestName)
}
