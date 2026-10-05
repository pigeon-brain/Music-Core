//go:build linux

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func offlineTestCache(t *testing.T, limit int64) *offlineCache {
	t.Helper()
	cache, err := newOfflineCache(filepath.Join(t.TempDir(), "cache"), limit)
	if err != nil {
		t.Fatal("create synthetic cache failed")
	}
	cache.free = func(*os.File) (uint64, error) { return offlineSpaceReserve, nil }
	t.Cleanup(func() { cache.close() })
	return cache
}

type offlineTestTransport func(*http.Request) (*http.Response, error)

func (f offlineTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func offlineTestMedia(body string) *remoteMedia {
	return &remoteMedia{base: "http://offline.example.test", client: &http.Client{Transport: offlineTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"audio/flac"}, "Content-Length": {strconv.Itoa(len(body))}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
}

func offlineTestStage(t *testing.T, cache *offlineCache, body string) *offlineStage {
	t.Helper()
	stage, err := cache.download(context.Background(), offlineTestMedia(body))
	if err != nil {
		t.Fatal("synthetic original download failed")
	}
	t.Cleanup(func() { cache.discard(stage) })
	return stage
}

func offlineTestSeed(t *testing.T, cache *offlineCache, body string, age time.Time) string {
	t.Helper()
	digest := sha256.Sum256([]byte(body))
	name := hex.EncodeToString(digest[:])
	file, err := transcodeOpen(cache.directory, name+".audio", os.O_CREATE|os.O_EXCL|os.O_RDWR)
	if err != nil {
		t.Fatal("create synthetic cached original failed")
	}
	defer file.Close()
	if _, err := io.WriteString(file, body); err != nil || transcodeTouch(file, age) != nil {
		t.Fatal("seed synthetic cached original failed")
	}
	return name
}

func offlineTestMissing(t *testing.T, directory *os.File) {
	t.Helper()
	entries, err := transcodeEntries(directory)
	if err != nil || len(entries) != 0 {
		t.Fatal("failed download retained a cache file")
	}
}

func TestOfflineCacheDownloadPublishOpen(t *testing.T) {
	body := "public audio"
	cache := offlineTestCache(t, int64(len(body)))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("offline transfer changed the original-byte protocol")
		}
		w.Header().Set("Content-Type", "audio/flac")
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	checks := 0
	cache.free = func(*os.File) (uint64, error) { checks++; return offlineSpaceReserve, nil }
	stage, err := cache.download(context.Background(), &remoteMedia{base: server.URL, client: server.Client()})
	if err != nil {
		t.Fatal("chunked original download failed")
	}
	defer cache.discard(stage)
	digest := sha256.Sum256([]byte(body))
	if !offlinePart.MatchString(stage.name) || stage.digest != hex.EncodeToString(digest[:]) || stage.size != int64(len(body)) || checks != 2 {
		t.Fatal("stage hash, size, name or free-space checks changed")
	}
	data, err := io.ReadAll(stage.file)
	if err != nil || string(data) != body {
		t.Fatal("stage descriptor is closed or not rewound")
	}
	_, _, err = cache.open(stage.digest, stage.size)
	offlineTestStatus(t, err, 502)
	if err := cache.publish(stage); err != nil {
		t.Fatal("publish failed")
	}
	if err := cache.publish(stage); err != nil {
		t.Fatal("repeated publish failed")
	}
	cache.discard(stage)
	cache.discard(stage)
	if _, err := stage.file.Stat(); err == nil {
		t.Fatal("discard retained the stage descriptor")
	}
	file, release, err := cache.open(stage.digest, stage.size)
	if err != nil {
		t.Fatal("published original could not be leased")
	}
	defer release()
	data, err = io.ReadAll(file)
	if err != nil || string(data) != body {
		t.Fatal("leased content changed")
	}
	for _, size := range []int64{0, stage.size - 1, stage.size + 1} {
		_, _, err = cache.open(stage.digest, size)
		offlineTestStatus(t, err, 502)
	}
	_, _, err = cache.open("../"+stage.digest, stage.size)
	offlineTestStatus(t, err, 502)
	release()
	cache.mu.Lock()
	leaked := len(cache.leases) != 0 || len(cache.stages) != 0
	cache.mu.Unlock()
	if leaked {
		t.Fatal("open failure or discard leaked bookkeeping")
	}
	if entries, err := transcodeEntries(cache.directory); err != nil || len(entries) != 1 || entries[0].Name() != stage.digest+".audio" {
		t.Fatal("publish left a partial file or lost cached content")
	}
}

func TestOfflineCacheDownloadFailures(t *testing.T) {
	for _, name := range []string{"limit", "empty", "pre_space", "write_space", "free_error", "http_failure", "invalid_mime", "size_changed", "truncated", "canceled"} {
		t.Run(name, func(t *testing.T) {
			cache := offlineTestCache(t, 3)
			body := "abc"
			status := 502
			if name == "empty" {
				body = ""
			}
			if name == "limit" {
				body = "abcd"
				status = 413
			}
			source := offlineTestMedia(body)
			if name == "size_changed" {
				source.size = 9
				status = 409
			}
			original := source.client.Transport
			requests := 0
			source.client.Transport = offlineTestTransport(func(r *http.Request) (*http.Response, error) {
				requests++
				response, err := original.RoundTrip(r)
				switch name {
				case "http_failure":
					response.StatusCode = 503
				case "invalid_mime":
					response.Header.Set("Content-Type", "text/html")
				case "truncated":
					response.Header.Set("Content-Length", "4")
				}
				return response, err
			})
			checks := 0
			cache.free = func(*os.File) (uint64, error) {
				checks++
				if name == "free_error" {
					return 0, os.ErrPermission
				}
				if name == "pre_space" || name == "write_space" && checks > 1 {
					return offlineSpaceReserve - 1, nil
				}
				return offlineSpaceReserve, nil
			}
			if name == "pre_space" || name == "write_space" {
				status = 507
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if name == "canceled" {
				cancel()
			}
			stage, err := cache.download(ctx, source)
			if stage != nil {
				t.Fatal("failed download returned a stage")
			}
			if name == "canceled" {
				if !errors.Is(err, context.Canceled) {
					t.Fatal("caller cancellation was lost")
				}
			} else {
				offlineTestStatus(t, err, status)
				if name == "empty" && err.Error() != "원격 음악 서버가 빈 원본을 보냈습니다." {
					t.Fatal("empty original message differs from Python")
				}
			}
			if (name == "pre_space" || name == "free_error" || name == "canceled") && requests != 0 {
				t.Fatal("preflight failure contacted the source")
			}
			offlineTestMissing(t, cache.directory)
		})
	}
}

func TestOfflineCacheParallelShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := offlineTestCache(t, 10)
		var running, peak atomic.Int32
		started := make(chan struct{}, 4)
		source := &remoteMedia{base: "http://offline.example.test", client: &http.Client{Transport: offlineTestTransport(func(r *http.Request) (*http.Response, error) {
			current := running.Add(1)
			defer running.Add(-1)
			for old := peak.Load(); current > old; old = peak.Load() {
				if peak.CompareAndSwap(old, current) {
					break
				}
			}
			started <- struct{}{}
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}}
		done := make(chan error, 4)
		for range 4 {
			go func() { _, err := cache.download(context.Background(), source); done <- err }()
		}
		synctest.Wait()
		if len(started) != 2 || peak.Load() != 2 {
			t.Fatal("download concurrency is not bounded at two")
		}
		if err := cache.close(); err != nil {
			t.Fatal("shutdown failed")
		}
		for range 4 {
			if !errors.Is(<-done, context.Canceled) {
				t.Fatal("shutdown did not cancel an active or waiting download")
			}
		}
		if running.Load() != 0 || len(cache.parallel) != 0 || len(started) != 2 {
			t.Fatal("shutdown retained or launched a transfer")
		}
		if entries, err := os.ReadDir(cache.directory.Name()); err != nil || len(entries) != 0 {
			t.Fatal("shutdown retained partial downloads")
		}
		_, err := cache.download(context.Background(), source)
		offlineTestStatus(t, err, 503)
	})
}

func TestOfflineCacheTimeout(t *testing.T) {
	for _, callerDeadline := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			cache := offlineTestCache(t, 10)
			source := &remoteMedia{base: "http://offline.example.test", client: &http.Client{Transport: offlineTestTransport(func(r *http.Request) (*http.Response, error) {
				<-r.Context().Done()
				return nil, r.Context().Err()
			})}}
			ctx := context.Background()
			limit := 180 * time.Second
			if callerDeadline {
				var cancel context.CancelFunc
				limit = 2 * time.Second
				ctx, cancel = context.WithTimeout(ctx, limit)
				defer cancel()
			}
			done := make(chan error, 1)
			go func() { _, err := cache.download(ctx, source); done <- err }()
			synctest.Wait()
			time.Sleep(limit - time.Nanosecond)
			synctest.Wait()
			if len(done) != 0 {
				t.Fatal("download timed out early")
			}
			time.Sleep(time.Nanosecond)
			err := <-done
			if callerDeadline {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("caller deadline was replaced")
				}
			} else {
				offlineTestStatus(t, err, 504)
				if err.Error() != "원격 원본 준비 시간이 초과됐습니다." {
					t.Fatal("timeout message differs from Python")
				}
			}
			offlineTestMissing(t, cache.directory)
		})
	}
}

func TestOfflineCacheTrimLeasesAndLRU(t *testing.T) {
	cache := offlineTestCache(t, 6)
	old := time.Unix(1700000000, 0)
	a := offlineTestSeed(t, cache, "aaa", old)
	b := offlineTestSeed(t, cache, "bbb", old.Add(time.Second))
	c := offlineTestSeed(t, cache, "ccc", old.Add(2*time.Second))
	file, release, err := cache.open(a, 3)
	if err != nil {
		t.Fatal("open old cached original failed")
	}
	defer release()
	// Make the leased entry oldest again, so a trim must explicitly skip it.
	if transcodeTouch(file, old) != nil || cache.trim(b) != nil {
		t.Fatal("protected trim failed")
	}
	if _, err := os.Stat(filepath.Join(cache.directory.Name(), c+".audio")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("trim did not remove the only unprotected entry")
	}
	if _, err := file.Stat(); err != nil {
		t.Fatal("trim closed a leased descriptor")
	}
	release()
	d := offlineTestSeed(t, cache, "ddd", old.Add(3*time.Second))
	if cache.trim("") != nil {
		t.Fatal("LRU trim failed")
	}
	if _, err := os.Stat(filepath.Join(cache.directory.Name(), a+".audio")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("LRU trim retained the oldest unleased original")
	}
	for _, digest := range []string{b, d} {
		if _, err := os.Stat(filepath.Join(cache.directory.Name(), digest+".audio")); err != nil {
			t.Fatal("LRU trim removed newer content")
		}
	}
}

func TestOfflineCacheCloseWaitsForLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := offlineTestCache(t, 10)
		digest := offlineTestSeed(t, cache, "abc", time.Now())
		file, release, err := cache.open(digest, 3)
		if err != nil {
			t.Fatal("open leased original failed")
		}
		defer release()
		closed := make(chan error, 1)
		go func() { closed <- cache.close() }()
		synctest.Wait()
		if len(closed) != 0 {
			t.Fatal("close did not wait for the lease")
		}
		_, _, err = cache.open(digest, 3)
		offlineTestStatus(t, err, 503)
		var releases sync.WaitGroup
		for range 20 {
			releases.Go(release)
		}
		releases.Wait()
		if <-closed != nil {
			t.Fatal("close after lease release failed")
		}
		if _, err := file.Stat(); err == nil || len(cache.leases) != 0 {
			t.Fatal("lease release retained a descriptor or counter")
		}
	})
}

func TestOfflineCacheHostileDestination(t *testing.T) {
	for _, kind := range []string{"symlink", "hardlink", "fifo", "directory"} {
		t.Run(kind, func(t *testing.T) {
			cache := offlineTestCache(t, 3)
			stage := offlineTestStage(t, cache, "abc")
			path := filepath.Join(cache.directory.Name(), stage.digest+".audio")
			target := filepath.Join(t.TempDir(), "retained")
			if os.WriteFile(target, []byte("retained"), 0640) != nil {
				t.Fatal("create synthetic link target failed")
			}
			var err error
			switch kind {
			case "symlink":
				err = os.Symlink(target, path)
			case "hardlink":
				err = os.Link(target, path)
			case "fifo":
				err = syscall.Mkfifo(path, 0600)
			case "directory":
				err = os.Mkdir(path, 0700)
			}
			if err != nil {
				t.Fatal("create synthetic hostile entry failed")
			}
			before, _ := os.Lstat(path)
			offlineTestStatus(t, cache.publish(stage), 502)
			_, _, err = cache.open(stage.digest, stage.size)
			offlineTestStatus(t, err, 502)
			if cache.trim("") != nil {
				t.Fatal("trim failed on a hostile entry")
			}
			cache.discard(stage)
			after, err := os.Lstat(path)
			if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() {
				t.Fatal("hostile entry was altered")
			}
			data, err := os.ReadFile(target)
			if err != nil || string(data) != "retained" {
				t.Fatal("external link target was altered")
			}
		})
	}
}

func TestOfflineCacheReplacedStagePreserved(t *testing.T) {
	cache := offlineTestCache(t, 3)
	stage := offlineTestStage(t, cache, "abc")
	path := filepath.Join(cache.directory.Name(), stage.name)
	if os.Rename(path, filepath.Join(t.TempDir(), "retained")) != nil || os.WriteFile(path, []byte("replacement"), 0600) != nil {
		t.Fatal("substitute stage name failed")
	}
	offlineTestStatus(t, cache.publish(stage), 502)
	cache.discard(stage)
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "replacement" {
		t.Fatal("discard removed a substituted stage name")
	}
}

func TestOfflineCacheStartupRecovery(t *testing.T) {
	cache := offlineTestCache(t, 100)
	directory := cache.directory.Name()
	old := time.Unix(1700000000, 0)
	a := offlineTestSeed(t, cache, "aaa", old)
	b := offlineTestSeed(t, cache, "bbb", old.Add(time.Second))
	stage := offlineTestStage(t, cache, "abc")
	// Model a terminated predecessor without invoking its normal cleanup.
	stage.file.Close()
	cache.mu.Lock()
	delete(cache.stages, stage)
	cache.mu.Unlock()
	for _, kind := range []string{"symlink", "hardlink", "fifo"} {
		name := strings.Repeat(map[string]string{"symlink": "b", "hardlink": "c", "fifo": "d"}[kind], 32) + ".part"
		path := filepath.Join(directory, name)
		target := filepath.Join(t.TempDir(), "retained")
		if os.WriteFile(target, []byte("retained"), 0640) != nil {
			t.Fatal("create recovery target failed")
		}
		var err error
		switch kind {
		case "symlink":
			err = os.Symlink(target, path)
		case "hardlink":
			err = os.Link(target, path)
		case "fifo":
			err = syscall.Mkfifo(path, 0600)
		}
		if err != nil {
			t.Fatal("create hostile recovery entry failed")
		}
	}
	if cache.close() != nil {
		t.Fatal("close predecessor failed")
	}
	reopened, err := newOfflineCache(directory, 3)
	if err != nil {
		t.Fatal("restart recovery failed")
	}
	defer reopened.close()
	for _, removed := range []string{stage.name, a + ".audio"} {
		if _, err := os.Lstat(filepath.Join(directory, removed)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("restart retained an orphan or exceeded its LRU budget")
		}
	}
	for _, retained := range []string{b + ".audio", strings.Repeat("b", 32) + ".part", strings.Repeat("c", 32) + ".part", strings.Repeat("d", 32) + ".part"} {
		if _, err := os.Lstat(filepath.Join(directory, retained)); err != nil {
			t.Fatal("restart removed a valid original or hostile entry")
		}
	}
}

func TestOfflineCacheHeldDirectoryAndStageCleanup(t *testing.T) {
	cache := offlineTestCache(t, 10)
	original := cache.directory.Name()
	moved := filepath.Join(filepath.Dir(original), "moved")
	if os.Rename(original, moved) != nil || os.Mkdir(original, 0700) != nil {
		t.Fatal("replace cache directory path failed")
	}
	published := offlineTestStage(t, cache, "published")
	if cache.publish(published) != nil {
		t.Fatal("publish using held directory failed")
	}
	unpublished := offlineTestStage(t, cache, "staged")
	if cache.close() != nil {
		t.Fatal("close with remaining stages failed")
	}
	for _, stage := range []*offlineStage{published, unpublished} {
		if _, err := stage.file.Stat(); err == nil {
			t.Fatal("close retained a stage descriptor")
		}
	}
	entries, err := os.ReadDir(moved)
	if err != nil || len(entries) != 1 || entries[0].Name() != published.digest+".audio" {
		t.Fatal("shutdown lost published content or retained a partial file")
	}
	if entries, err := os.ReadDir(original); err != nil || len(entries) != 0 {
		t.Fatal("cache followed a replaced directory path")
	}
}
