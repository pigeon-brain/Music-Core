package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"sync"
	"testing"
	"testing/synctest"
)

func offlineTestStatus(t *testing.T, err error, status int) {
	t.Helper()
	var failure *coreHTTPError
	if !errors.As(err, &failure) || failure.Status != status {
		t.Fatalf("offline failure status mismatch; expected %d", status)
	}
}

// Lock lifetime is platform independent; checked filesystem tests use the real
// Linux constructor separately. This also exercises shutdown on Windows.
func offlineTestLockCache(t *testing.T) *offlineCache {
	t.Helper()
	directory, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal("open synthetic cache directory failed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &offlineCache{directory: directory, free: transcodeFree, limit: 1, ctx: ctx, cancel: cancel,
		parallel: make(chan struct{}, 2), done: make(chan struct{}), locks: make(map[string]*offlineAssetLock),
		leases: make(map[string]int), stages: make(map[*offlineStage]bool)}
}

func TestOfflineCacheAssetLockCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := offlineTestLockCache(t)
		defer cache.close()
		releaseA, err := cache.lock(context.Background(), "asset-a")
		if err != nil {
			t.Fatal("initial asset lock failed")
		}
		defer releaseA()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		waiter := make(chan error, 1)
		go func() {
			release, err := cache.lock(ctx, "asset-a")
			if release != nil {
				release()
			}
			waiter <- err
		}()
		synctest.Wait()
		if len(waiter) != 0 {
			t.Fatal("same asset ran concurrently")
		}
		releaseB, err := cache.lock(context.Background(), "asset-b")
		if err != nil {
			t.Fatal("unrelated asset was blocked")
		}
		releaseB()
		cancel()
		if !errors.Is(<-waiter, context.Canceled) {
			t.Fatal("waiting asset cancellation was lost")
		}
		cache.mu.Lock()
		valid := len(cache.locks) == 1 && cache.locks["asset-a"].users == 1
		cache.mu.Unlock()
		if !valid {
			t.Fatal("canceled waiter leaked a lock reference")
		}
		var releases sync.WaitGroup
		for range 20 {
			releases.Go(releaseA)
		}
		releases.Wait()
		cache.mu.Lock()
		empty := len(cache.locks) == 0
		cache.mu.Unlock()
		if !empty {
			t.Fatal("released asset lock was retained")
		}
	})
}

func TestOfflineCacheCloseWaitsForAssetLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := offlineTestLockCache(t)
		release, err := cache.lock(context.Background(), "asset")
		if err != nil {
			t.Fatal("initial asset lock failed")
		}
		defer release()
		waiter := make(chan error, 1)
		go func() {
			unlock, err := cache.lock(context.Background(), "asset")
			if unlock != nil {
				unlock()
			}
			waiter <- err
		}()
		synctest.Wait()
		closed := make(chan error, 1)
		go func() { closed <- cache.close() }()
		synctest.Wait()
		if !errors.Is(<-waiter, context.Canceled) || len(closed) != 0 {
			t.Fatal("close failed to cancel waiters or wait for the active lock")
		}
		_, err = cache.lock(context.Background(), "new")
		offlineTestStatus(t, err, 503)
		release()
		if <-closed != nil || cache.close() != nil {
			t.Fatal("cache close failed")
		}
		if _, err := cache.directory.Stat(); err == nil {
			t.Fatal("closed cache retained its directory descriptor")
		}
	})
}

func TestOfflineCacheSinkHashAndPeriodicSpace(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "sink")
	if err != nil {
		t.Fatal("create synthetic sink failed")
	}
	defer file.Close()
	chunk := bytes.Repeat([]byte{0x7c}, 64<<10)
	calls := 0
	sink := &offlineSink{ctx: context.Background(), file: file, limit: int64(66 * len(chunk)), digest: sha256.New(), free: func(*os.File) (uint64, error) {
		calls++
		return offlineSpaceReserve, nil
	}}
	want := sha256.New()
	for i := range 66 {
		if n, err := sink.Write(chunk); n != len(chunk) || err != nil {
			t.Fatal("bounded sink write failed")
		}
		want.Write(chunk)
		if calls != 1+i/64 {
			t.Fatal("disk reserve cadence differs from Python _Sink")
		}
	}
	if sink.size != int64(66*len(chunk)) || !bytes.Equal(sink.digest.Sum(nil), want.Sum(nil)) {
		t.Fatal("streamed SHA-256 or length mismatch")
	}
	_, err = sink.Write([]byte{1})
	offlineTestStatus(t, err, 413)
	_, again := sink.Write(nil)
	if again != err {
		t.Fatal("first writer error was not preserved")
	}
	if sink.Close() != nil {
		t.Fatal("sink close failed")
	}
	if _, err := file.Stat(); err != nil {
		t.Fatal("sink closed the stage descriptor")
	}
}

func TestOfflineCacheSinkSpaceFailure(t *testing.T) {
	for _, failedCheck := range []int{1, 2} {
		t.Run(string(rune('0'+failedCheck)), func(t *testing.T) {
			file, err := os.CreateTemp(t.TempDir(), "sink")
			if err != nil {
				t.Fatal("create synthetic sink failed")
			}
			defer file.Close()
			checks := 0
			sink := &offlineSink{ctx: context.Background(), file: file, limit: 8 << 20, digest: sha256.New(), free: func(*os.File) (uint64, error) {
				checks++
				if checks == failedCheck {
					return offlineSpaceReserve - 1, nil
				}
				return offlineSpaceReserve, nil
			}}
			chunk := make([]byte, 64<<10)
			for err == nil {
				_, err = sink.Write(chunk)
			}
			offlineTestStatus(t, err, 507)
			wantSize := int64(0)
			if failedCheck == 2 {
				wantSize = 4 << 20
			}
			info, _ := file.Stat()
			if sink.size != wantSize || info.Size() != wantSize || checks != failedCheck {
				t.Fatal("space failure wrote rejected bytes")
			}
		})
	}
}

func TestOfflineCacheUnsupportedPlatform(t *testing.T) {
	if transcodeSupported {
		t.Skip("other-platform boundary")
	}
	cache, err := newOfflineCache(t.TempDir(), 1)
	if cache != nil {
		t.Fatal("unsupported platform created a cache")
	}
	offlineTestStatus(t, err, 503)
}

func TestOfflineCacheSinkIOAndCancellationErrors(t *testing.T) {
	for _, kind := range []string{"free_error", "write_error", "canceled"} {
		t.Run(kind, func(t *testing.T) {
			file, err := os.CreateTemp(t.TempDir(), "sink")
			if err != nil {
				t.Fatal("create synthetic sink failed")
			}
			defer file.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if kind == "write_error" {
				file.Close()
			} else if kind == "canceled" {
				cancel()
			}
			sink := &offlineSink{ctx: ctx, file: file, limit: 10, digest: sha256.New(), free: func(*os.File) (uint64, error) {
				if kind == "free_error" {
					return 0, os.ErrPermission
				}
				return offlineSpaceReserve, nil
			}}
			n, err := sink.Write([]byte("data"))
			if kind == "canceled" {
				if !errors.Is(err, context.Canceled) {
					t.Fatal("sink cancellation was lost")
				}
			} else {
				offlineTestStatus(t, err, 502)
			}
			if n != 0 || sink.size != 0 {
				t.Fatal("failed writer advanced the digest length")
			}
		})
	}
}

// Hold the asynchronous AfterFunc propagation until the operation returns.
// Done and Err still expose cancellation synchronously, as a real parent does.
type offlineDelayedAfterFunc struct{ context.Context }

func (c offlineDelayedAfterFunc) Value(any) any { return nil }
func (c offlineDelayedAfterFunc) AfterFunc(func()) func() bool {
	return func() bool { return true }
}

func TestOfflineCacheShutdownBeforeAfterFunc(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := offlineTestLockCache(t)
		defer cache.close()
		cache.ctx = offlineDelayedAfterFunc{cache.ctx}
		cache.parallel <- struct{}{}
		cache.parallel <- struct{}{}
		defer func() { <-cache.parallel }()
		checks := 0
		cache.free = func(*os.File) (uint64, error) {
			checks++
			return 0, os.ErrPermission
		}
		done := make(chan error, 1)
		go func() {
			_, err := cache.download(context.Background(), &remoteMedia{})
			done <- err
		}()
		synctest.Wait()
		cache.cancel()
		<-cache.parallel // Completion of an old transfer frees a slot at shutdown.
		if err := <-done; !errors.Is(err, context.Canceled) || checks != 0 {
			t.Fatal("queued download started before asynchronous cancellation arrived")
		}
	})
	synctest.Test(t, func(t *testing.T) {
		cache := offlineTestLockCache(t)
		defer cache.close()
		cache.ctx = offlineDelayedAfterFunc{cache.ctx}
		release, err := cache.lock(context.Background(), "asset")
		if err != nil {
			t.Fatal("initial lock failed")
		}
		defer release()
		done := make(chan error, 1)
		go func() {
			unlock, err := cache.lock(context.Background(), "asset")
			if unlock != nil {
				unlock()
			}
			done <- err
		}()
		synctest.Wait()
		cache.cancel()
		release()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal("queued lock was granted before asynchronous cancellation arrived")
		}
	})
}
