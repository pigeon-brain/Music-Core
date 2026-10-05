package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type artworkCacheTestResult struct {
	value artworkBytes
	err   error
}

// Done is evaluated by the waiting select (or by a queued owner's context
// registration). This makes attachment observable without sleeps or polling.
type artworkCacheTestContext struct {
	context.Context
	entered chan struct{}
	once    sync.Once
}

func (ctx *artworkCacheTestContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.entered) })
	return ctx.Context.Done()
}

func artworkCacheTestAwait(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(4 * time.Second):
		t.Fatal("synthetic artwork barrier did not complete")
	}
}

func artworkCacheTestReceive(t *testing.T, result <-chan artworkCacheTestResult) artworkCacheTestResult {
	t.Helper()
	select {
	case value := <-result:
		return value
	case <-time.After(4 * time.Second):
		t.Fatal("synthetic artwork request did not complete")
		return artworkCacheTestResult{}
	}
}

func artworkCacheTestAsync(r *artworkRuntime, ctx context.Context, key string, size int, load func(context.Context) (artworkBytes, error)) <-chan artworkCacheTestResult {
	result := make(chan artworkCacheTestResult, 1)
	go func() {
		value, err := r.get(ctx, key, size, 0, load)
		result <- artworkCacheTestResult{value: value, err: err}
	}()
	return result
}

func artworkCacheTestIdle(t *testing.T, r *artworkRuntime) {
	t.Helper()
	r.mu.Lock()
	pending := len(r.pending)
	r.mu.Unlock()
	if pending != 0 || len(r.jobs) != 0 {
		t.Fatal("artwork cache retained an in-flight job")
	}
}

func TestArtworkCacheMemoryBoundsAndExpiry(t *testing.T) {
	r := newArtworkRuntime("", 0, func(_ context.Context, data []byte, _ int) ([]byte, string, error) { return data, "image/webp", nil })
	defer r.close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var loads atomic.Int32
	load := func(context.Context) (artworkBytes, error) {
		loads.Add(1)
		return artworkBytes{data: []byte("synthetic thumbnail"), mime: "image/png"}, nil
	}
	before := time.Now()
	if _, err := r.get(ctx, "remote", 384, 300*time.Second, load); err != nil {
		t.Fatal("synthetic remote thumbnail failed")
	}
	after := time.Now()
	r.mu.Lock()
	expires := r.items["remote"].Value.(artworkCacheEntry).expires
	r.mu.Unlock()
	if expires.Before(before.Add(300*time.Second)) || expires.After(after.Add(300*time.Second)) {
		t.Fatal("remote thumbnail TTL is not 300 seconds")
	}
	if _, err := r.get(ctx, "remote", 384, 300*time.Second, load); err != nil || loads.Load() != 1 {
		t.Fatal("live remote thumbnail missed RAM cache")
	}
	r.mu.Lock()
	entry := r.items["remote"].Value.(artworkCacheEntry)
	entry.expires = time.Now().Add(-time.Second)
	r.items["remote"].Value = entry
	r.mu.Unlock()
	if _, err := r.get(ctx, "remote", 384, 300*time.Second, load); err != nil || loads.Load() != 2 {
		t.Fatal("expired remote thumbnail did not reload")
	}
	before = time.Now()
	if _, err := r.get(ctx, "negative", 960, 300*time.Second, func(context.Context) (artworkBytes, error) { return artworkBytes{}, nil }); err != nil {
		t.Fatal("negative thumbnail failed")
	}
	after = time.Now()
	r.mu.Lock()
	expires = r.items["negative"].Value.(artworkCacheEntry).expires
	r.mu.Unlock()
	if expires.Before(before.Add(60*time.Second)) || expires.After(after.Add(60*time.Second)) {
		t.Fatal("negative cache did not use 60 seconds independent of remote TTL")
	}
	if value, err := r.get(ctx, "negative", 960, 0, load); err != nil || len(value.data) != 0 || loads.Load() != 2 {
		t.Fatal("negative RAM cache was not used")
	}
	r.mu.Lock()
	entry = r.items["negative"].Value.(artworkCacheEntry)
	entry.expires = time.Now().Add(-time.Second)
	r.items["negative"].Value = entry
	r.mu.Unlock()
	if value, err := r.get(ctx, "negative", 960, 0, load); err != nil || len(value.data) == 0 || loads.Load() != 3 {
		t.Fatal("expired negative cache did not reload")
	}
	r.mu.Lock()
	if !r.items["negative"].Value.(artworkCacheEntry).expires.IsZero() {
		r.mu.Unlock()
		t.Fatal("positive local thumbnail unexpectedly expires")
	}
	r.mu.Unlock()
	artworkCacheTestIdle(t, r)

	t.Run("LRU_byte_and_entry_limits", func(t *testing.T) {
		cache := newArtworkRuntime("", 0, nil)
		defer cache.close()
		// Shared synthetic backing bytes keep this bounds test small; accounting
		// deliberately counts each cache entry's full length, just like real data.
		value := artworkBytes{data: make([]byte, 3<<20), mime: "image/webp"}
		cache.remember("a", value, 0)
		cache.remember("b", value, 0)
		cache.remember("c", value, 0)
		if cache.items["a"] != nil || cache.bytes != 6<<20 || len(cache.items) != 2 {
			t.Fatal("RAM byte limit did not evict the least recent thumbnail")
		}
		if _, err := cache.get(ctx, "b", 384, 0, load); err != nil {
			t.Fatal("LRU hit failed")
		}
		cache.remember("d", value, 0)
		if cache.items["c"] != nil || cache.items["b"] == nil || cache.items["d"] == nil || cache.bytes != 6<<20 {
			t.Fatal("RAM cache hit did not update eviction order")
		}
		cache.close()
		entries := newArtworkRuntime("", 0, nil)
		defer entries.close()
		for i := 0; i < 257; i++ {
			entries.remember(fmt.Sprintf("entry-%03d", i), artworkBytes{data: []byte{1}, mime: "image/webp"}, 0)
		}
		if len(entries.items) != 256 || entries.items["entry-000"] != nil || entries.bytes != 256 {
			t.Fatal("RAM entry cap is not 256")
		}
		entries.remember("too-large", artworkBytes{data: make([]byte, (8<<20)+1), mime: "image/webp"}, 0)
		if entries.items["too-large"] != nil || entries.bytes != 256 {
			t.Fatal("individual oversized thumbnail entered RAM cache")
		}
	})
	t.Run("errors_are_not_negative_cached", func(t *testing.T) {
		var attempts atomic.Int32
		fail := func(context.Context) (artworkBytes, error) {
			attempts.Add(1)
			return artworkBytes{}, errors.New("synthetic failure")
		}
		for i := 0; i < 2; i++ {
			if _, err := r.get(ctx, "failure", 384, 0, fail); err == nil {
				t.Fatal("failed thumbnail became successful negative result")
			}
		}
		if attempts.Load() != 2 {
			t.Fatal("failed producer was cached")
		}
	})
}

func TestArtworkCacheOriginalFlightWithoutRetention(t *testing.T) {
	var loads, renders atomic.Int32
	r := newArtworkRuntime("", 0, func(_ context.Context, data []byte, _ int) ([]byte, string, error) {
		renders.Add(1)
		return data, "image/webp", nil
	})
	defer r.close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	load := func(ctx context.Context) (artworkBytes, error) {
		loads.Add(1)
		close(entered)
		select {
		case <-release:
			return artworkBytes{data: []byte("original"), mime: "image/png"}, nil
		case <-ctx.Done():
			return artworkBytes{}, ctx.Err()
		}
	}
	owner := artworkCacheTestAsync(r, ctx, "original", 0, load)
	artworkCacheTestAwait(t, entered)
	waitContext := &artworkCacheTestContext{Context: ctx, entered: make(chan struct{})}
	waiter := artworkCacheTestAsync(r, waitContext, "original", 0, func(context.Context) (artworkBytes, error) {
		return artworkBytes{}, errors.New("unexpected second producer")
	})
	artworkCacheTestAwait(t, waitContext.entered)
	once.Do(func() { close(release) })
	for _, result := range []artworkCacheTestResult{artworkCacheTestReceive(t, owner), artworkCacheTestReceive(t, waiter)} {
		if result.err != nil || string(result.value.data) != "original" {
			t.Fatal("original in-flight sharing failed")
		}
	}
	if loads.Load() != 1 || renders.Load() != 0 {
		t.Fatal("original shared read decoded or duplicated its source")
	}
	if value, err := r.get(ctx, "original", 0, 0, func(context.Context) (artworkBytes, error) {
		loads.Add(1)
		return artworkBytes{data: []byte("reread"), mime: "image/png"}, nil
	}); err != nil || string(value.data) != "reread" || loads.Load() != 2 {
		t.Fatal("completed original bytes were cached")
	}
	r.mu.Lock()
	retained := len(r.items) != 0 || r.bytes != 0
	r.mu.Unlock()
	if retained {
		t.Fatal("original bytes entered RAM cache")
	}
	artworkCacheTestIdle(t, r)
}

func TestArtworkCacheCancellationAndShutdown(t *testing.T) {
	t.Run("cancelled_waiter_keeps_owner_alive", func(t *testing.T) {
		r := newArtworkRuntime("", 0, func(_ context.Context, data []byte, _ int) ([]byte, string, error) { return data, "image/webp", nil })
		defer r.close()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		defer once.Do(func() { close(release) })
		owner := artworkCacheTestAsync(r, ctx, "shared", 384, func(ctx context.Context) (artworkBytes, error) {
			close(entered)
			select {
			case <-release:
				return artworkBytes{data: []byte("shared"), mime: "image/png"}, nil
			case <-ctx.Done():
				return artworkBytes{}, ctx.Err()
			}
		})
		artworkCacheTestAwait(t, entered)
		waitCtx, stop := context.WithCancel(ctx)
		defer stop()
		observed := &artworkCacheTestContext{Context: waitCtx, entered: make(chan struct{})}
		waiter := artworkCacheTestAsync(r, observed, "shared", 384, func(context.Context) (artworkBytes, error) {
			return artworkBytes{}, errors.New("unexpected waiter producer")
		})
		artworkCacheTestAwait(t, observed.entered)
		stop()
		if result := artworkCacheTestReceive(t, waiter); !errors.Is(result.err, context.Canceled) {
			t.Fatal("cancelled waiter did not detach")
		}
		once.Do(func() { close(release) })
		if result := artworkCacheTestReceive(t, owner); result.err != nil || string(result.value.data) != "shared" {
			t.Fatal("waiter cancellation interrupted shared owner")
		}
		artworkCacheTestIdle(t, r)
	})
	t.Run("cancelled_owner_releases_FD_and_live_waiter_retries_own_source", func(t *testing.T) {
		r := newArtworkRuntime("", 0, nil)
		defer r.close()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		path := filepath.Join(t.TempDir(), "synthetic-original")
		if os.WriteFile(path, []byte("WXYZ"), 0600) != nil {
			t.Fatal("synthetic original setup failed")
		}
		ownerFile, err := os.Open(path)
		if err != nil {
			t.Fatal("synthetic owner FD open failed")
		}
		defer ownerFile.Close()
		waiterFile, err := os.Open(path)
		if err != nil {
			t.Fatal("synthetic waiter FD open failed")
		}
		defer waiterFile.Close()
		ownerCtx, stop := context.WithCancel(ctx)
		defer stop()
		entered := make(chan struct{})
		owner := artworkCacheTestAsync(r, ownerCtx, "original-retry", 0, func(ctx context.Context) (artworkBytes, error) {
			defer ownerFile.Close()
			close(entered)
			<-ctx.Done()
			return artworkBytes{}, ctx.Err()
		})
		artworkCacheTestAwait(t, entered)
		observed := &artworkCacheTestContext{Context: ctx, entered: make(chan struct{})}
		var retryLoads atomic.Int32
		waiter := artworkCacheTestAsync(r, observed, "original-retry", 0, func(context.Context) (artworkBytes, error) {
			retryLoads.Add(1)
			// File.Stat on a closed Windows handle reports an OS-specific error;
			// File.Read provides the portable os.ErrClosed descriptor contract.
			if _, err := ownerFile.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
				return artworkBytes{}, errors.New("cancelled owner FD still held")
			}
			data, err := io.ReadAll(waiterFile)
			return artworkBytes{data: data, mime: "image/png"}, err
		})
		artworkCacheTestAwait(t, observed.entered)
		stop()
		if result := artworkCacheTestReceive(t, owner); !errors.Is(result.err, context.Canceled) {
			t.Fatal("cancelled original owner did not terminate")
		}
		if result := artworkCacheTestReceive(t, waiter); result.err != nil || string(result.value.data) != "WXYZ" || retryLoads.Load() != 1 {
			t.Fatalf("live waiter failed to retry own FD: error_type=%T retry_loads=%d byte_count=%d", result.err, retryLoads.Load(), len(result.value.data))
		}
		artworkCacheTestIdle(t, r)
	})
	t.Run("two_job_gate_and_queued_cancellation", func(t *testing.T) {
		r := newArtworkRuntime("", 0, nil)
		defer r.close()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		first, second := make(chan struct{}), make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		defer once.Do(func() { close(release) })
		load := func(signal chan struct{}) func(context.Context) (artworkBytes, error) {
			return func(ctx context.Context) (artworkBytes, error) {
				close(signal)
				select {
				case <-release:
					return artworkBytes{}, nil
				case <-ctx.Done():
					return artworkBytes{}, ctx.Err()
				}
			}
		}
		a := artworkCacheTestAsync(r, ctx, "gate-a", 384, load(first))
		artworkCacheTestAwait(t, first)
		b := artworkCacheTestAsync(r, ctx, "gate-b", 384, load(second))
		artworkCacheTestAwait(t, second)
		queuedCtx, stop := context.WithCancel(ctx)
		defer stop()
		observed := &artworkCacheTestContext{Context: queuedCtx, entered: make(chan struct{})}
		var thirdLoads atomic.Int32
		c := artworkCacheTestAsync(r, observed, "gate-c", 384, func(context.Context) (artworkBytes, error) { thirdLoads.Add(1); return artworkBytes{}, nil })
		artworkCacheTestAwait(t, observed.entered)
		if len(r.jobs) != 2 || thirdLoads.Load() != 0 {
			t.Fatal("artwork job gate admitted more than two producers")
		}
		stop()
		if result := artworkCacheTestReceive(t, c); !errors.Is(result.err, context.Canceled) {
			t.Fatal("queued producer did not cancel")
		}
		once.Do(func() { close(release) })
		if artworkCacheTestReceive(t, a).err != nil || artworkCacheTestReceive(t, b).err != nil || thirdLoads.Load() != 0 {
			t.Fatal("queued cancellation affected active producers")
		}
		artworkCacheTestIdle(t, r)
	})
	t.Run("close_cancels_active_queued_and_waiting_requests", func(t *testing.T) {
		r := newArtworkRuntime("", 0, nil)
		defer r.close()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		first, second := make(chan struct{}), make(chan struct{})
		load := func(signal chan struct{}) func(context.Context) (artworkBytes, error) {
			return func(ctx context.Context) (artworkBytes, error) {
				close(signal)
				<-ctx.Done()
				return artworkBytes{}, ctx.Err()
			}
		}
		a := artworkCacheTestAsync(r, ctx, "close-a", 384, load(first))
		artworkCacheTestAwait(t, first)
		b := artworkCacheTestAsync(r, ctx, "close-b", 384, load(second))
		artworkCacheTestAwait(t, second)
		queued := &artworkCacheTestContext{Context: ctx, entered: make(chan struct{})}
		var queuedLoads atomic.Int32
		c := artworkCacheTestAsync(r, queued, "close-c", 384, func(context.Context) (artworkBytes, error) { queuedLoads.Add(1); return artworkBytes{}, nil })
		artworkCacheTestAwait(t, queued.entered)
		observed := &artworkCacheTestContext{Context: ctx, entered: make(chan struct{})}
		waiter := artworkCacheTestAsync(r, observed, "close-a", 384, func(context.Context) (artworkBytes, error) {
			return artworkBytes{}, errors.New("unexpected closed waiter producer")
		})
		artworkCacheTestAwait(t, observed.entered)
		closed := make(chan struct{})
		go func() { r.close(); close(closed) }()
		for _, result := range []<-chan artworkCacheTestResult{a, b, c, waiter} {
			if artworkCacheTestReceive(t, result).err == nil {
				t.Fatal("closed runtime returned success")
			}
		}
		artworkCacheTestAwait(t, closed)
		if queuedLoads.Load() != 0 {
			t.Fatal("runtime close ran queued producer")
		}
		if _, err := r.get(ctx, "new", 0, 0, func(context.Context) (artworkBytes, error) { return artworkBytes{}, nil }); err == nil {
			t.Fatal("runtime accepted request after close")
		}
		artworkCacheTestIdle(t, r)
	})
}

func artworkCacheTestWebP(t *testing.T) []byte {
	t.Helper()
	// Tiny actual Pillow WebP from the synthetic HTTP fixture, not music data.
	data, err := base64.StdEncoding.DecodeString("UklGRjYAAABXRUJQVlA4ICoAAACQAQCdASoDAAIAAUAmJaACdLoAA5gA/vhff/W17bw3j/+cS/kj9Au0AAA=")
	if err != nil {
		t.Fatal("invalid synthetic WebP fixture")
	}
	return data
}

func TestArtworkCacheDiskLifecycle(t *testing.T) {
	if !transcodeSupported {
		t.Skip("descriptor-relative cache tests require Linux")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	webp := artworkCacheTestWebP(t)
	render := func(_ context.Context, data []byte, _ int) ([]byte, string, error) { return data, "image/webp", nil }
	t.Run("private_atomic_writes_incremental_counters_and_cold_hit", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "cache")
		r := newArtworkRuntime(dir, 1<<20, render)
		defer r.close()
		if r.directory == nil {
			t.Fatal("native cache directory was not opened")
		}
		r.diskWrite("atomic", artworkBytes{data: webp, mime: "image/webp"})
		name := artworkCacheName("atomic")
		held, err := transcodeOpen(r.directory, name, os.O_RDONLY)
		if err != nil {
			t.Fatal("synthetic cache descriptor open failed")
		}
		defer held.Close()
		r.diskMu.Lock()
		checked := r.diskChecked
		r.diskMu.Unlock()
		larger := append(append([]byte{}, webp...), []byte("synthetic trailing bytes")...)
		r.diskWrite("atomic", artworkBytes{data: larger, mime: "image/webp"})
		old, err := io.ReadAll(held)
		if err != nil || !bytes.Equal(old, webp) {
			t.Fatal("atomic publication rewrote a previously held descriptor")
		}
		current, ok := r.diskRead("atomic")
		if !ok || !bytes.Equal(current.data, larger) {
			t.Fatal("atomic replacement was not visible to new readers")
		}
		r.diskMu.Lock()
		count, total, rechecked := r.diskCount, r.diskBytes, r.diskChecked
		r.diskMu.Unlock()
		if count != 1 || total != int64(len(larger)) || !checked.Equal(rechecked) {
			t.Fatal("incremental replacement counters triggered an unnecessary full scan")
		}
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("thumbnail file is not private")
		}
		info, err = os.Stat(dir)
		if err != nil || info.Mode().Perm() != 0700 {
			t.Fatal("thumbnail directory is not private")
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 {
			t.Fatal("atomic cache write retained temporary files")
		}
		r.close()
		cold := newArtworkRuntime(dir, 1<<20, func(context.Context, []byte, int) ([]byte, string, error) {
			return nil, "", errors.New("unexpected cold render")
		})
		defer cold.close()
		value, err := cold.get(ctx, "atomic", 384, 0, func(context.Context) (artworkBytes, error) {
			return artworkBytes{}, errors.New("unexpected cold source load")
		})
		if err != nil || !bytes.Equal(value.data, larger) {
			t.Fatal("local thumbnail cold disk hit loaded the source")
		}
		cold.close()
		if cold.directory != nil {
			t.Fatal("runtime close retained directory descriptor")
		}
	})
	t.Run("original_remote_and_missing_results_never_persist", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "cache")
		r := newArtworkRuntime(dir, 1<<20, render)
		defer r.close()
		load := func(context.Context) (artworkBytes, error) { return artworkBytes{data: webp, mime: "image/webp"}, nil }
		if _, err := r.get(ctx, "original", 0, 0, load); err != nil {
			t.Fatal("original read failed")
		}
		if _, err := r.get(ctx, "remote", 384, 300*time.Second, load); err != nil {
			t.Fatal("remote read failed")
		}
		if _, err := r.get(ctx, "missing", 384, 0, func(context.Context) (artworkBytes, error) { return artworkBytes{}, nil }); err != nil {
			t.Fatal("negative read failed")
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Fatal("original/remote/negative result persisted to disk")
		}
		if r.items["original"] != nil {
			t.Fatal("original result retained in RAM")
		}
	})
	t.Run("oldest_eviction_and_periodic_external_reconciliation", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "cache")
		r := newArtworkRuntime(dir, int64(2*len(webp)), render)
		defer r.close()
		for i, key := range []string{"a", "b"} {
			r.diskWrite(key, artworkBytes{data: webp, mime: "image/webp"})
			stamp := time.Unix(int64(100+i), 0)
			if os.Chtimes(filepath.Join(dir, artworkCacheName(key)), stamp, stamp) != nil {
				t.Fatal("synthetic disk age setup failed")
			}
		}
		r.diskWrite("c", artworkBytes{data: webp, mime: "image/webp"})
		if _, err := os.Stat(filepath.Join(dir, artworkCacheName("a"))); !os.IsNotExist(err) {
			t.Fatal("disk byte budget did not evict oldest cache file")
		}
		r.diskMu.Lock()
		count, total := r.diskCount, r.diskBytes
		r.diskMu.Unlock()
		if count != 2 || total != int64(2*len(webp)) {
			t.Fatal("disk eviction counters diverged")
		}
		if os.Remove(filepath.Join(dir, artworkCacheName("b"))) != nil {
			t.Fatal("synthetic external cache deletion failed")
		}
		r.diskMu.Lock()
		r.diskChecked = time.Now().Add(-2 * time.Minute)
		r.diskMu.Unlock()
		r.diskWrite("d", artworkBytes{data: webp, mime: "image/webp"})
		r.diskMu.Lock()
		count, total = r.diskCount, r.diskBytes
		r.diskMu.Unlock()
		if count != 2 || total != int64(2*len(webp)) {
			t.Fatal("periodic reconciliation did not account for external deletion")
		}
	})
	t.Run("symlink_cache_entries_and_held_directory_anchor", func(t *testing.T) {
		base := t.TempDir()
		dir := filepath.Join(base, "cache")
		outside := filepath.Join(base, "outside")
		if os.Mkdir(outside, 0700) != nil {
			t.Fatal("synthetic outside directory setup failed")
		}
		target := filepath.Join(outside, "keep")
		if os.WriteFile(target, []byte("KEEP"), 0600) != nil {
			t.Fatal("synthetic outside target setup failed")
		}
		r := newArtworkRuntime(dir, 1<<20, render)
		defer r.close()
		if os.Symlink(target, filepath.Join(dir, artworkCacheName("linked"))) != nil {
			t.Fatal("synthetic cache symlink setup failed")
		}
		if _, ok := r.diskRead("linked"); ok {
			t.Fatal("cache reader followed a symlink")
		}
		r.diskWrite("linked", artworkBytes{data: webp, mime: "image/webp"})
		if raw, err := os.ReadFile(target); err != nil || string(raw) != "KEEP" {
			t.Fatal("cache publication changed symlink target")
		}
		moved := filepath.Join(base, "moved")
		// Both verified literal targets remain inside this test's temporary root.
		if filepath.Dir(dir) != base || filepath.Dir(moved) != base {
			t.Fatal("unexpected cache rename boundary")
		}
		if os.Rename(dir, moved) != nil || os.Symlink(outside, dir) != nil {
			t.Fatal("synthetic directory replacement failed")
		}
		r.diskWrite("anchored", artworkBytes{data: webp, mime: "image/webp"})
		if _, err := os.Stat(filepath.Join(moved, artworkCacheName("anchored"))); err != nil {
			t.Fatal("cache lost held directory identity")
		}
		if _, err := os.Stat(filepath.Join(outside, artworkCacheName("anchored"))); !os.IsNotExist(err) {
			t.Fatal("cache followed replacement directory symlink")
		}
		unsafe := newArtworkRuntime(filepath.Join(dir, "nested"), 1<<20, render)
		defer unsafe.close()
		if unsafe.directory != nil {
			t.Fatal("cache constructor followed symlink ancestor")
		}
	})
	t.Run("invalid_and_unrelated_files_are_not_cache_payloads", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "cache")
		r := newArtworkRuntime(dir, int64(len(webp)), render)
		defer r.close()
		invalid := filepath.Join(dir, artworkCacheName("invalid"))
		if os.WriteFile(invalid, []byte("invalid image"), 0600) != nil {
			t.Fatal("synthetic invalid cache file setup failed")
		}
		if _, ok := r.diskRead("invalid"); ok {
			t.Fatal("cache accepted non-WebP bytes")
		}
		if os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("KEEP"), 0600) != nil || os.WriteFile(filepath.Join(dir, ".incomplete.tmp"), []byte("KEEP"), 0600) != nil {
			t.Fatal("synthetic unrelated file setup failed")
		}
		r.diskWrite("valid", artworkBytes{data: webp, mime: "image/webp"})
		for _, name := range []string{"keep.txt", ".incomplete.tmp"} {
			raw, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil || string(raw) != "KEEP" {
				t.Fatal("disk cleanup removed unrelated/incomplete file")
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal("synthetic cache enumeration failed")
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "."+artworkCacheName("valid")) {
				t.Fatal("atomic temporary file leaked")
			}
		}
	})
}
