package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed playback_bitrate_fixture.json
var playbackBitrateFixtures []byte

type playbackBitrateFixture struct {
	Name, Extension, SHA256 string
	Bytes                   string `json:"bytes_b64"`
	Bitrate                 float64
	Covered                 bool
	FFprobeValid            bool `json:"ffprobe_valid"`
	FFprobe                 struct {
		Format struct {
			Name string `json:"format_name"`
		}
	}
}

func playbackBitrateCases(t *testing.T) []playbackBitrateFixture {
	t.Helper()
	var fixture struct {
		Mutagen string
		Cases   []playbackBitrateFixture
	}
	if err := json.Unmarshal(playbackBitrateFixtures, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 || fixture.Mutagen != "1.48.1" {
		t.Fatal("actual Mutagen 1.48.1 encoded fixtures required")
	}
	return fixture.Cases
}
func playbackBitrateFixtureFile(t *testing.T, root string, item playbackBitrateFixture) string {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(item.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != item.SHA256 {
		t.Fatal("synthetic fixture hash changed")
	}
	path := filepath.Join(root, item.Name+item.Extension)
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal("synthetic fixture write failed")
	}
	return path
}
func TestPlaybackBitratePythonHeaders(t *testing.T) {
	root := t.TempDir()
	cases := playbackBitrateCases(t)
	values := map[string]float64{}
	for _, item := range cases {
		t.Run(item.Name, func(t *testing.T) {
			path := playbackBitrateFixtureFile(t, root, item)
			file, err := os.Open(path)
			if err != nil {
				t.Fatal("fixture open failed")
			}
			defer file.Close()
			value, err := playbackBitrateHeader(context.Background(), file, item.FFprobe.Format.Name)
			if err != nil {
				value = 0
			}
			if value != item.Bitrate {
				t.Fatalf("header bitrate=%v; actual Mutagen=%v; error=%v", value, item.Bitrate, err)
			}
			values[item.Name] = value
			if item.Covered && values[strings.TrimSuffix(item.Name, "-cover")] != value {
				t.Fatal("cover changed measured audio bitrate")
			}
		})
	}
	t.Logf("actual encoded Mutagen fixtures=%d", len(cases))
}
func TestPlaybackBitrateFIFOAndZero(t *testing.T) {
	var cache playbackBitrateCache
	defer cache.close()
	calls := 0
	probe := func(context.Context) (float64, error) { calls++; return 0, nil }
	first := playbackBitrateKey{"first", "hash"}
	if value, err := cache.load(context.Background(), first, probe); err != nil || value != 0 {
		t.Fatal("zero insertion failed")
	}
	for index := 0; index < 1023; index++ {
		_, err := cache.load(context.Background(), playbackBitrateKey{fmt.Sprint(index), "hash"}, probe)
		if err != nil {
			t.Fatal(err)
		}
	}
	_, _ = cache.load(context.Background(), first, probe)
	if calls != 1024 {
		t.Fatal("zero value did not stay cached")
	}
	_, _ = cache.load(context.Background(), playbackBitrateKey{"new", "hash"}, probe)
	if _, exists := cache.values[first]; exists || len(cache.values) != 1024 || cache.fifo.Len() != 1024 {
		t.Fatal("FIFO hit renewed order or exceeded bound")
	}
	_, _ = cache.load(context.Background(), playbackBitrateKey{"new", "changed-hash"}, probe)
	if calls != 1026 {
		t.Fatal("new content hash reused old measurement")
	}
	if _, exists := cache.values[playbackBitrateKey{"new", "hash"}]; !exists {
		t.Fatal("hash versions did not use distinct keys")
	}
	failed := errors.New("synthetic resolve failure")
	for index := 0; index < 2; index++ {
		_, err := cache.load(context.Background(), playbackBitrateKey{"failed", "hash"}, func(context.Context) (float64, error) { calls++; return 0, failed })
		if !errors.Is(err, failed) {
			t.Fatal("resolve failure was swallowed")
		}
	}
	if calls != 1028 {
		t.Fatal("resolve failure was cached")
	}
}
func TestPlaybackBitrateConcurrentAndClose(t *testing.T) {
	var cache playbackBitrateCache
	var active, maximum, calls atomic.Int32
	entered := make(chan struct{}, 2)
	probe := func(ctx context.Context) (float64, error) {
		calls.Add(1)
		count := active.Add(1)
		defer active.Add(-1)
		for old := maximum.Load(); count > old; old = maximum.Load() {
			if maximum.CompareAndSwap(old, count) {
				break
			}
		}
		entered <- struct{}{}
		<-ctx.Done()
		return 0, ctx.Err()
	}
	var workers sync.WaitGroup
	results := make(chan error, 20)
	for index := 0; index < 20; index++ {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			_, err := cache.load(context.Background(), playbackBitrateKey{fmt.Sprint(index), "hash"}, probe)
			results <- err
		}(index)
	}
	for index := 0; index < 2; index++ {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("bounded probe did not start")
		}
	}
	cache.close()
	cache.close()
	workers.Wait()
	close(results)
	for err := range results {
		if !errors.Is(err, errPlaybackBitrateClosed) {
			t.Fatalf("close did not cancel job: %T", err)
		}
	}
	if maximum.Load() != 2 || calls.Load() != 2 || active.Load() != 0 || len(cache.values) != 0 || len(cache.flights) != 0 {
		t.Fatal("probe concurrency/close invariant failed")
	}
}
func TestPlaybackBitrateSingleFlightAndCancellation(t *testing.T) {
	var cache playbackBitrateCache
	defer cache.close()
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	probe := func(context.Context) (float64, error) { calls.Add(1); close(started); <-release; return 96000, nil }
	first := make(chan error, 1)
	key := playbackBitrateKey{"same", "hash"}
	go func() {
		value, err := cache.load(context.Background(), key, probe)
		if err == nil && value != 96000 {
			err = errors.New("invalid bitrate")
		}
		first <- err
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.load(ctx, key, probe); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled waiter ignored cancellation")
	}
	var waiters sync.WaitGroup
	errorsFound := make(chan error, 12)
	for index := 0; index < 12; index++ {
		waiters.Add(1)
		go func() {
			defer waiters.Done()
			value, err := cache.load(context.Background(), key, probe)
			if err == nil && value != 96000 {
				err = errors.New("invalid shared bitrate")
			}
			errorsFound <- err
		}()
	}
	close(release)
	waiters.Wait()
	close(errorsFound)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	for err := range errorsFound {
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("same hash measured more than once")
	}
}

type playbackBitrateTx struct {
	pgx.Tx
	asset mediaAsset
	calls int
	err   error
}
type playbackBitrateRow struct{ tx *playbackBitrateTx }

func (tx *playbackBitrateTx) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	tx.calls++
	return playbackBitrateRow{tx}
}
func (row playbackBitrateRow) Scan(dest ...any) error {
	if row.tx.err != nil {
		return row.tx.err
	}
	a := row.tx.asset
	values := []string{a.Library, a.Relative, a.Size, a.Mtime, a.Revision, a.Status, a.Root, a.Identity, a.LibraryStatus}
	for index, value := range values {
		*dest[index].(*string) = value
	}
	*dest[9].(*bool) = a.Remote
	return nil
}
func TestPlaybackBitrateResolveErrorsNotCached(t *testing.T) {
	for _, item := range []struct {
		name   string
		asset  mediaAsset
		err    error
		status int
	}{
		{"missing", mediaAsset{}, pgx.ErrNoRows, 404},
		{"remote", mediaAsset{Remote: true}, nil, 409},
		{"remote-root", mediaAsset{Root: "navidrome:synthetic"}, nil, 409},
		{"disconnected", mediaAsset{Status: "unavailable"}, nil, 409},
		{"revision", mediaAsset{Status: "available", LibraryStatus: "available", Revision: "changed"}, nil, 409},
	} {
		t.Run(item.name, func(t *testing.T) {
			var cache playbackBitrateCache
			defer cache.close()
			tx := &playbackBitrateTx{asset: item.asset, err: item.err}
			for count := 0; count < 2; count++ {
				_, err := cache.bitrate(context.Background(), tx, "asset", "hash")
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != item.status {
					t.Fatalf("resolve error type=%T", err)
				}
			}
			if tx.calls != 2 || len(cache.values) != 0 {
				t.Fatal("resolve error was cached")
			}
		})
	}
}
