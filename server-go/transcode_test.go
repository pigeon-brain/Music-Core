package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

type transcodeFixture struct {
	PureCases []struct {
		Revision string         `json:"revision"`
		Profile  map[string]any `json:"profile"`
		Start    float64        `json:"start"`
		Key      string         `json:"key"`
		Command  []string       `json:"command"`
	} `json:"pure_cases"`
	CachedHTTP struct {
		BodyLength int `json:"body_length"`
		Cases      []struct {
			Method         string            `json:"method"`
			RequestHeaders map[string]string `json:"request_headers"`
			Status         int               `json:"status"`
			Headers        map[string]string `json:"headers"`
			BodyLength     int               `json:"body_length"`
			BodySHA256     string            `json:"body_sha256"`
		} `json:"cases"`
	} `json:"cached_http"`
}

//go:embed transcode_fixture.json
var transcodeFixtureJSON []byte

func transcodeLoadFixture(t *testing.T) transcodeFixture {
	t.Helper()
	var fixture transcodeFixture
	decoder := json.NewDecoder(bytes.NewReader(transcodeFixtureJSON))
	decoder.UseNumber()
	if err := decoder.Decode(&fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func TestTranscodePythonFixture(t *testing.T) {
	for i, c := range transcodeLoadFixture(t).PureCases {
		key, err := transcodeCacheKey(c.Revision, c.Profile, c.Start)
		if err != nil || key != c.Key {
			t.Fatalf("case %d cache key mismatch: %v", i, err)
		}
		command, err := transcodeCommand("synthetic-ffmpeg", "/proc/self/fd/3", c.Profile, c.Start)
		if err != nil || !reflect.DeepEqual(command, c.Command) {
			t.Fatalf("case %d command mismatch: %v\ngot %q\nwant %q", i, err, command, c.Command)
		}
	}
	// Go quality's whole float64 representations retain Python's normal int key.
	p := map[string]any{"codec": "mp3", "kbps": 192, "sample_rate": 44100, "channels": float64(2)}
	a, _ := transcodeCacheKey("r", p, 0)
	p["channels"] = int64(2)
	b, _ := transcodeCacheKey("r", p, 0)
	if a != b {
		t.Fatal("quality internal numeric representation changes cache key")
	}
}

func TestTranscodeValidation(t *testing.T) {
	p := map[string]any{"codec": "mp3", "kbps": 192, "sample_rate": 44100, "channels": 2}
	for _, start := range []float64{-1, math.NaN(), math.Inf(1)} {
		if transcodeValidate(p, start) == nil {
			t.Fatal("invalid start accepted")
		}
	}
	for _, item := range []struct {
		key   string
		value any
	}{{"codec", "http"}, {"kbps", 63}, {"kbps", math.Inf(1)}, {"sample_rate", 44101}, {"channels", 0}, {"channels", 3}, {"channels", true}, {"channels", "2"}} {
		copy := map[string]any{}
		for k, v := range p {
			copy[k] = v
		}
		copy[item.key] = item.value
		if transcodeValidate(copy, 0) == nil {
			t.Fatalf("accepted invalid %s", item.key)
		}
	}
	for _, cfg := range []transcodeConfig{{CacheBytes: 1}, {CacheBytes: 65 << 30}, {MaxJobs: 9}, {MaxJobs: -1}} {
		if _, err := newTranscoder(cfg); err == nil {
			t.Fatal("invalid limits accepted")
		}
	}
}

// This is a real subprocess, with the same inherited checked FD as FFmpeg.
// It provides controlled pauses/errors, not a mocked exec or in-memory writer.
func TestTranscodeChildProcess(t *testing.T) {
	mode := os.Getenv("MUSIC_GO_TRANSCODE_CHILD")
	if mode == "" {
		return
	}
	input := os.NewFile(3, "checked-source")
	raw, err := io.ReadAll(io.NewSectionReader(input, 0, 1<<20))
	if err != nil || string(raw) != "validated-input" {
		os.Exit(11)
	}
	if mode == "fail" {
		_, _ = io.WriteString(os.Stderr, "synthetic-secret-must-not-escape")
		os.Exit(7)
	}
	if mode == "large" {
		chunk := bytes.Repeat([]byte{'x'}, 65536)
		for i := 0; i < 300; i++ {
			if _, err := os.Stdout.Write(chunk); err != nil {
				os.Exit(8)
			}
		}
		os.Exit(0)
	}
	if mode == "hold-large" {
		chunk := bytes.Repeat([]byte{'x'}, 65536)
		for i := 0; i < 160; i++ {
			if _, err := os.Stdout.Write(chunk); err != nil {
				os.Exit(8)
			}
		}
		for {
			time.Sleep(time.Second)
		}
	}
	_, _ = os.Stdout.Write(bytes.Repeat([]byte{'a'}, 65536))
	if mode == "hold" {
		for {
			time.Sleep(time.Second)
		}
	}
	if mode == "gated" {
		var signal [1]byte
		if _, err := io.ReadFull(os.Stdin, signal[:]); err != nil {
			os.Exit(9)
		}
	}
	if mode == "delayed" || mode == "fail-after" {
		time.Sleep(300 * time.Millisecond)
	}
	if mode == "fail-after" {
		os.Exit(7)
	}
	_, _ = os.Stdout.Write(bytes.Repeat([]byte{'b'}, 1024))
	os.Exit(0)
}

func transcodeTestService(t *testing.T, mode string, maxJobs int) (*transcoder, *os.File) {
	t.Helper()
	if !transcodeSupported {
		t.Skip("checked-descriptor process adapter requires Linux")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	service, err := newTranscoder(transcodeConfig{Directory: filepath.Join(t.TempDir(), "cache"), Binary: exe, CacheBytes: 16 << 20, MaxJobs: maxJobs})
	if err != nil {
		t.Fatal(err)
	}
	service.command = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestTranscodeChildProcess$")
		cmd.Env = append(os.Environ(), "MUSIC_GO_TRANSCODE_CHILD="+mode)
		return cmd
	}
	source, err := os.CreateTemp(t.TempDir(), "source")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(source, "validated-input"); err != nil {
		t.Fatal(err)
	}
	// Parent cursor stays at EOF. Both the controlled ReadAt producer and real
	// FFmpeg's /proc/self/fd/3 open read the checked bytes independently of it.
	t.Cleanup(func() { _ = service.close(); source.Close() })
	return service, source
}

func transcodeTestProfile() map[string]any {
	return map[string]any{"codec": "mp3", "kbps": 192, "sample_rate": 44100, "channels": 2}
}

func transcodeTestGatedService(t *testing.T) (*transcoder, *os.File, func()) {
	t.Helper()
	service, source := transcodeTestService(t, "gated", 1)
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { read.Close(); write.Close() })
	factory := service.command
	service.command = func(ctx context.Context, binary string, args ...string) *exec.Cmd {
		cmd := factory(ctx, binary, args...)
		cmd.Stdin = read
		return cmd
	}
	resume := func() {
		t.Helper()
		if _, err := write.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
		write.Close()
	}
	return service, source, resume
}
func transcodeWait(t *testing.T, j *transcodeJob) {
	t.Helper()
	select {
	case <-j.done:
	case <-time.After(5 * time.Second):
		t.Fatal("producer did not finish")
	}
}
func transcodeWaitBytes(t *testing.T, tcode *transcoder, j *transcodeJob) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		tcode.mu.Lock()
		size, failed, changed := j.size, j.failed, j.changed
		tcode.mu.Unlock()
		if failed {
			t.Fatal("producer failed before bytes")
		}
		if size > 0 {
			return
		}
		select {
		case <-changed:
		case <-deadline.C:
			t.Fatal("no producer bytes")
		}
	}
}

func TestTranscodeSharedCancellationAndShutdown(t *testing.T) {
	service, source := transcodeTestService(t, "hold", 1)
	profile := transcodeTestProfile()
	j, err := service.acquire(source, "one", profile, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := service.acquire(source, "one", profile, 0)
	if err != nil || other != j {
		t.Fatal("same key not shared")
	}
	transcodeWaitBytes(t, service, j)
	if _, err := service.acquire(source, "two", profile, 0); err == nil {
		t.Fatal("parallel cap not enforced")
	} else {
		var e *coreHTTPError
		if !errors.As(err, &e) || e.Status != 429 {
			t.Fatal("incorrect cap error")
		}
	}
	service.release(j)
	service.mu.Lock()
	readers, started, failed := j.readers, service.started, j.failed
	service.mu.Unlock()
	if readers != 1 || started != 1 || failed {
		t.Fatal("one reader disconnect canceled shared producer")
	}
	service.release(other)
	transcodeWait(t, j)
	if !j.failed {
		t.Fatal("last reader did not cancel")
	}
	if _, err := os.Stat(filepath.Join(service.config.Directory, j.key+".audio")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial file retained")
	}
	_, _ = source.Seek(0, 0)
	j, err = service.acquire(source, "three", profile, 0)
	if err != nil {
		t.Fatal(err)
	}
	transcodeWaitBytes(t, service, j)
	if err := service.close(); err != nil {
		t.Fatal(err)
	}
	transcodeWait(t, j)
	if !j.failed {
		t.Fatal("shutdown did not cancel")
	}
	service.release(j)
	if _, err := service.acquire(source, "four", profile, 0); err == nil {
		t.Fatal("closed service acquired work")
	}
}

func TestTranscodeCachedHTTPPythonFixture(t *testing.T) {
	service, source := transcodeTestService(t, "complete", 2)
	profile := transcodeTestProfile()
	j, err := service.acquire(source, "synthetic-revision", profile, 0)
	if err != nil {
		t.Fatal(err)
	}
	transcodeWait(t, j)
	if !j.complete || j.failed {
		t.Fatal("synthetic producer failed")
	}
	service.release(j)
	fixture := transcodeLoadFixture(t)
	for i, c := range fixture.CachedHTTP.Cases {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(c.Method, "/synthetic", nil)
		for k, v := range c.RequestHeaders {
			r.Header.Set(k, v)
		}
		if err := service.serve(w, r, source, "synthetic-revision", profile, 0); err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		response := w.Result()
		raw, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(raw)
		if response.StatusCode != c.Status || len(raw) != c.BodyLength || hex.EncodeToString(digest[:]) != c.BodySHA256 {
			t.Fatalf("case %d HTTP/body mismatch: status=%d bytes=%d", i, response.StatusCode, len(raw))
		}
		for _, key := range []string{"content-type", "content-length", "content-range", "accept-ranges", "cache-control", "referrer-policy", "x-content-type-options"} {
			if response.Header.Get(key) != c.Headers[key] {
				t.Fatalf("case %d %s: got %q want %q", i, key, response.Header.Get(key), c.Headers[key])
			}
		}
	}
	if service.started != 1 {
		t.Fatal("cached responses restarted producer")
	}
	// A new service adopts the completion marker without running a process.
	if err := service.close(); err != nil {
		t.Fatal(err)
	}
	second, err := newTranscoder(service.config)
	if err != nil {
		t.Fatal(err)
	}
	defer second.close()
	w := httptest.NewRecorder()
	if err := second.serve(w, httptest.NewRequest("GET", "/", nil), source, "synthetic-revision", profile, 0); err != nil {
		t.Fatal(err)
	}
	if second.started != 0 || w.Body.Len() != fixture.CachedHTTP.BodyLength {
		t.Fatal("restart did not adopt complete cache")
	}
}

func TestTranscodeStreamingHeadersAndDisconnect(t *testing.T) {
	service, source := transcodeTestService(t, "hold", 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := service.serve(w, r, source, "stream", transcodeTestProfile(), 0); err != nil {
			writeCoreFailure(w, r, err, "synthetic")
		}
	}))
	defer server.Close()
	first, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if first.ContentLength != -1 || first.Header.Get("Accept-Ranges") != "none" || first.Header.Get("Content-Type") != "audio/mpeg" {
		t.Fatal("stream fabricated length/range")
	}
	buf := make([]byte, 65536)
	if _, err := io.ReadFull(first.Body, buf); err != nil {
		t.Fatal(err)
	}
	second, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(second.Body, buf); err != nil {
		t.Fatal(err)
	}
	first.Body.Close()
	service.mu.Lock()
	started := service.started
	service.mu.Unlock()
	if started != 1 {
		t.Fatal("HTTP readers did not share process")
	}
	second.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		service.mu.Lock()
		jobs := len(service.jobs)
		service.mu.Unlock()
		if jobs == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("disconnect did not clean producer")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTranscodePendingHEADAndFailure(t *testing.T) {
	for _, mode := range []string{"hold", "fail", "fail-after"} {
		t.Run(mode, func(t *testing.T) {
			service, source := transcodeTestService(t, mode, 2)
			w := httptest.NewRecorder()
			r := httptest.NewRequest("HEAD", "/", nil)
			err := service.serve(w, r, source, "head", transcodeTestProfile(), 0)
			if mode == "fail" {
				var e *coreHTTPError
				if !errors.As(err, &e) || e.Status != 502 || strings.Contains(err.Error(), "synthetic-secret") {
					t.Fatal("failure contract leaked stderr")
				}
				if w.Body.Len() != 0 {
					t.Fatal("failure wrote body")
				}
			} else {
				if err != nil || w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "0" || w.Header().Get("Accept-Ranges") != "none" {
					t.Fatal("pending HEAD mismatch")
				}
			}
			entries, err := os.ReadDir(service.config.Directory)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatal("canceled/failed partial cached")
			}
		})
	}
}

func TestTranscodeFailureAfterHeadersAborts(t *testing.T) {
	service, source := transcodeTestService(t, "fail-after", 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := service.serve(w, r, source, "bad", transcodeTestProfile(), 0); err != nil {
			writeCoreFailure(w, r, err, "synthetic")
		}
	}))
	defer server.Close()
	response, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if _, err := io.ReadAll(response.Body); err == nil {
		t.Fatal("failed partial masqueraded as successful HTTP body")
	}
}

func TestTranscodeBoundsAndSourceMutation(t *testing.T) {
	t.Run("total-active-cache", func(t *testing.T) {
		service, source := transcodeTestService(t, "hold-large", 2)
		first, err := service.acquire(source, "active-one", transcodeTestProfile(), 0)
		if err != nil {
			t.Fatal(err)
		}
		defer service.release(first)
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for {
			service.mu.Lock()
			size, changed := first.size, first.changed
			service.mu.Unlock()
			if size == 10<<20 {
				break
			}
			select {
			case <-changed:
			case <-deadline.C:
				t.Fatal("first producer not ready")
			}
		}
		second, err := service.acquire(source, "active-two", transcodeTestProfile(), 0)
		if err != nil {
			t.Fatal(err)
		}
		transcodeWait(t, second)
		service.mu.Lock()
		used, failed := service.used, second.failed
		service.mu.Unlock()
		if !failed || used > 16<<20 {
			t.Fatal("simultaneous producers exceeded total cache bound")
		}
		service.release(second)
	})
	t.Run("size", func(t *testing.T) {
		service, source := transcodeTestService(t, "large", 1)
		j, err := service.acquire(source, "large", transcodeTestProfile(), 0)
		if err != nil {
			t.Fatal(err)
		}
		transcodeWait(t, j)
		if !j.failed || j.size > service.config.CacheBytes {
			t.Fatal("cache bound not enforced")
		}
		service.release(j)
	})
	t.Run("reserve", func(t *testing.T) {
		service, source := transcodeTestService(t, "complete", 1)
		service.free = func(*os.File) (uint64, error) { return 127 << 20, nil }
		if _, err := service.acquire(source, "reserve", transcodeTestProfile(), 0); err == nil {
			t.Fatal("startup disk reserve ignored")
		} else {
			var e *coreHTTPError
			if !errors.As(err, &e) || e.Status != 507 {
				t.Fatal("reserve status mismatch")
			}
		}
	})
	t.Run("writing-reserve", func(t *testing.T) {
		service, source := transcodeTestService(t, "complete", 1)
		calls := 0
		service.free = func(*os.File) (uint64, error) {
			calls++
			if calls == 1 {
				return 128 << 20, nil
			}
			return (64 << 20) - 1, nil
		}
		j, err := service.acquire(source, "write", transcodeTestProfile(), 0)
		if err != nil {
			t.Fatal(err)
		}
		transcodeWait(t, j)
		if !j.failed || j.size != 0 {
			t.Fatal("write disk reserve ignored")
		}
		service.release(j)
	})
	for _, change := range []string{"size", "mtime", "unchanged"} {
		t.Run("mutation-"+change, func(t *testing.T) {
			service, source, resume := transcodeTestGatedService(t)
			before, err := source.Stat()
			if err != nil {
				t.Fatal(err)
			}
			j, err := service.acquire(source, "mutation-"+change, transcodeTestProfile(), 0)
			if err != nil {
				t.Fatal(err)
			}
			defer service.release(j)
			transcodeWaitBytes(t, service, j)
			service.mu.Lock()
			finished := j.complete || j.failed
			service.mu.Unlock()
			if finished {
				t.Fatal("producer finished before mutation barrier")
			}
			switch change {
			case "size":
				if _, err := source.WriteAt([]byte("appended"), before.Size()); err != nil {
					t.Fatal(err)
				}
				// Restore mtime to exercise the size guard independently, even on
				// filesystems where an immediate same-size write preserves mtime.
				if err := os.Chtimes(source.Name(), before.ModTime(), before.ModTime()); err != nil {
					t.Fatal(err)
				}
			case "mtime":
				if _, err := source.WriteAt([]byte("changed"), 0); err != nil {
					t.Fatal(err)
				}
				changed := before.ModTime().Add(2 * time.Second)
				if err := os.Chtimes(source.Name(), changed, changed); err != nil {
					t.Fatal(err)
				}
			}
			after, err := source.Stat()
			if err != nil {
				t.Fatal(err)
			}
			if change == "size" && (after.Size() == before.Size() || !after.ModTime().Equal(before.ModTime())) {
				t.Fatal("size-only mutation not established")
			}
			if change == "mtime" && (after.Size() != before.Size() || after.ModTime().Equal(before.ModTime())) {
				t.Fatal("mtime-only mutation not established")
			}
			if change == "unchanged" && (after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime())) {
				t.Fatal("stable source changed")
			}
			resume()
			transcodeWait(t, j)
			if change == "unchanged" {
				if !j.complete || j.failed {
					t.Fatal("stable checked source rejected")
				}
			} else if !j.failed || j.complete {
				t.Fatalf("%s mutation accepted", change)
			}
		})
	}
	t.Run("replaced-path", func(t *testing.T) {
		service, source, resume := transcodeTestGatedService(t)
		j, err := service.acquire(source, "replace", transcodeTestProfile(), 0)
		if err != nil {
			t.Fatal(err)
		}
		transcodeWaitBytes(t, service, j)
		path := source.Name()
		if err := os.Rename(path, path+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("different-file"), 0600); err != nil {
			t.Fatal(err)
		}
		resume()
		transcodeWait(t, j)
		if !j.complete {
			t.Fatal("checked FD was replaced by pathname")
		}
		service.release(j)
	})
}

func TestTranscodeCacheSafetyAndTrim(t *testing.T) {
	t.Run("held-directory", func(t *testing.T) {
		service, source := transcodeTestService(t, "complete", 1)
		profile := transcodeTestProfile()
		j, err := service.acquire(source, "held", profile, 0)
		if err != nil {
			t.Fatal(err)
		}
		transcodeWait(t, j)
		service.release(j)
		old := service.config.Directory + ".old"
		if err := os.Rename(service.config.Directory, old); err != nil {
			t.Fatal(err)
		}
		external := t.TempDir()
		if err := os.Symlink(external, service.config.Directory); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		if err := service.serve(w, httptest.NewRequest("GET", "/", nil), source, "held", profile, 0); err != nil || w.Body.Len() != 66560 {
			t.Fatal("held cache descriptor was replaced by pathname")
		}
		entries, err := os.ReadDir(external)
		if err != nil || len(entries) != 0 {
			t.Fatal("renamed cache wrote through replacement symlink")
		}
	})
	for _, which := range []string{"directory", "ancestor", "audio", "ready"} {
		t.Run(which, func(t *testing.T) {
			service, source := transcodeTestService(t, "complete", 1)
			external := filepath.Join(t.TempDir(), "external")
			if err := os.WriteFile(external, []byte("preserve-me"), 0600); err != nil {
				t.Fatal(err)
			}
			key, _ := transcodeCacheKey("symlink", transcodeTestProfile(), 0)
			if which == "directory" || which == "ancestor" {
				folder := t.TempDir()
				link := filepath.Join(t.TempDir(), "link")
				if err := os.Symlink(folder, link); err != nil {
					t.Fatal(err)
				}
				service.config.Directory = link
				if which == "ancestor" {
					service.config.Directory = filepath.Join(link, "leaf")
				}
			} else {
				if err := os.MkdirAll(service.config.Directory, 0700); err != nil {
					t.Fatal(err)
				}
				if which == "ready" {
					if err := os.WriteFile(filepath.Join(service.config.Directory, key+".audio"), []byte("partial"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink(external, filepath.Join(service.config.Directory, key+"."+which)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := service.acquire(source, "symlink", transcodeTestProfile(), 0); err == nil {
				t.Fatal("symlink cache accepted")
			}
			raw, err := os.ReadFile(external)
			if err != nil || string(raw) != "preserve-me" {
				t.Fatal("external symlink target mutated")
			}
		})
	}
	t.Run("trim", func(t *testing.T) {
		service, source := transcodeTestService(t, "complete", 1)
		dir, err := transcodeDirectory(service.config.Directory)
		if err != nil {
			t.Fatal(err)
		}
		dir.Close()
		for i := 0; i < 2; i++ {
			key := strings.Repeat(strconv.Itoa(i+1), 64)
			path := filepath.Join(service.config.Directory, key+".audio")
			f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Truncate(10 << 20); err != nil {
				t.Fatal(err)
			}
			f.Close()
			if err := os.WriteFile(filepath.Join(service.config.Directory, key+".ready"), []byte(strconv.Itoa(10<<20)), 0600); err != nil {
				t.Fatal(err)
			}
			stamp := time.Now().Add(time.Duration(i-2) * time.Hour)
			if err := os.Chtimes(path, stamp, stamp); err != nil {
				t.Fatal(err)
			}
		}
		orphan := strings.Repeat("f", 64) + ".source"
		if err := os.WriteFile(filepath.Join(service.config.Directory, orphan), []byte("orphan"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(service.config.Directory, "unrelated"), []byte("preserve"), 0600); err != nil {
			t.Fatal(err)
		}
		j, err := service.acquire(source, "trim-new", transcodeTestProfile(), 0)
		if err != nil {
			t.Fatal(err)
		}
		transcodeWait(t, j)
		service.release(j)
		if _, err := os.Stat(filepath.Join(service.config.Directory, strings.Repeat("1", 64)+".audio")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("oldest completed file retained")
		}
		if _, err := os.Stat(filepath.Join(service.config.Directory, orphan)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("orphan spool retained")
		}
		if raw, err := os.ReadFile(filepath.Join(service.config.Directory, "unrelated")); err != nil || string(raw) != "preserve" {
			t.Fatal("unrelated file removed")
		}
		info, _ := os.Stat(service.config.Directory)
		if info.Mode().Perm() != 0700 {
			t.Fatal("cache directory not private")
		}
		entries, _ := os.ReadDir(service.config.Directory)
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".audio") || strings.HasSuffix(entry.Name(), ".ready") {
				info, _ := entry.Info()
				if info.Mode().Perm() != 0600 {
					t.Fatal("cache file not private")
				}
			}
		}
	})
}

func transcodeWriteWAV(t *testing.T, path string) {
	t.Helper()
	samples := 44100 * 2
	data := make([]byte, samples*4)
	for i := 0; i < samples; i++ {
		binary.LittleEndian.PutUint16(data[i*4:], uint16(int16(12000*math.Sin(float64(i)*2*math.Pi*440/44100))))
		binary.LittleEndian.PutUint16(data[i*4+2:], uint16(int16(12000*math.Sin(float64(i)*2*math.Pi*660/44100))))
	}
	var out bytes.Buffer
	out.WriteString("RIFF")
	_ = binary.Write(&out, binary.LittleEndian, uint32(36+len(data)))
	out.WriteString("WAVEfmt ")
	_ = binary.Write(&out, binary.LittleEndian, uint32(16))
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))
	_ = binary.Write(&out, binary.LittleEndian, uint16(2))
	_ = binary.Write(&out, binary.LittleEndian, uint32(44100))
	_ = binary.Write(&out, binary.LittleEndian, uint32(44100*4))
	_ = binary.Write(&out, binary.LittleEndian, uint16(4))
	_ = binary.Write(&out, binary.LittleEndian, uint16(16))
	out.WriteString("data")
	_ = binary.Write(&out, binary.LittleEndian, uint32(len(data)))
	out.Write(data)
	if err := os.WriteFile(path, out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestTranscodeActualFFmpeg(t *testing.T) {
	if !transcodeSupported {
		t.Skip("Linux checked FD adapter")
	}
	binaryPath := os.Getenv("MUSIC_GO_TRANSCODE_TEST_FFMPEG")
	if binaryPath == "" {
		binaryPath = "ffmpeg"
	}
	resolved, err := exec.LookPath(binaryPath)
	if err != nil {
		t.Skip("FFmpeg not installed; explicit Linux runtime gate remains required")
	}
	path := filepath.Join(t.TempDir(), "synthetic.wav")
	transcodeWriteWAV(t, path)
	source, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	service, err := newTranscoder(transcodeConfig{Directory: filepath.Join(t.TempDir(), "cache"), Binary: resolved, CacheBytes: 16 << 20, MaxJobs: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer service.close()
	for _, profile := range []map[string]any{transcodeTestProfile(), {"codec": "flac", "sample_rate": 22050, "bit_depth": 16}, {"codec": "flac", "sample_rate": 48000, "bit_depth": 24}} {
		j, err := service.acquire(source, "real-synthetic", profile, 0.125)
		if err != nil {
			t.Fatal(err)
		}
		transcodeWait(t, j)
		if !j.complete || j.size <= 0 {
			service.release(j)
			t.Fatal("actual FFmpeg failed")
		}
		service.release(j)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Range", "bytes=0-15")
		if err := service.serve(w, r, source, "real-synthetic", profile, 0.125); err != nil || w.Code != 206 || w.Body.Len() != 16 {
			t.Fatal("actual completed encode Range failed")
		}
		// Decode with the actual tool into finite PCM. Do not expose stderr/paths.
		key, _ := transcodeCacheKey("real-synthetic", profile, 0.125)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(ctx, resolved, "-nostdin", "-loglevel", "error", "-i", filepath.Join(service.config.Directory, key+".audio"), "-f", "s16le", "-c:a", "pcm_s16le", "pipe:1")
		cmd.Stderr = io.Discard
		raw, err := cmd.Output()
		cancel()
		if err != nil || len(raw) < 10000 {
			t.Fatal("actual encode could not be decoded")
		}
	}
	if service.started != 3 {
		t.Fatal("actual completed responses re-encoded")
	}
}
