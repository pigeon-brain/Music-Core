package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"math/big"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	offlineSpaceReserve    uint64 = 128 << 20
	offlineSpacePeriod     int64  = 4 << 20
	offlineDownloadTimeout        = 180 * time.Second
)

var (
	offlineDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
	offlinePart   = regexp.MustCompile(`^[0-9a-f]{32}\.part$`)
)

func offlinePrepareFailure() error {
	return &coreHTTPError{502, "원격 원본을 준비하지 못했습니다. 저장소 연결을 확인하세요."}
}
func offlineBudgetFailure() error {
	return &coreHTTPError{413, "이 곡은 서버의 원격 오프라인 보관 한도를 초과합니다."}
}
func offlineSpaceFailure() error {
	return &coreHTTPError{507, "서버의 원격 오프라인 임시 공간이 부족합니다."}
}
func offlineClosedFailure() error {
	return &coreHTTPError{503, "원격 오프라인 보관 기능이 종료됐습니다."}
}

type offlineAssetLock struct {
	slot  chan struct{}
	users int
}

type offlineStage struct {
	file         *os.File
	name, digest string
	size         int64
}

type offlineCache struct {
	directory *os.File
	free      func(*os.File) (uint64, error)
	limit     int64
	ctx       context.Context
	cancel    context.CancelFunc
	parallel  chan struct{}

	mu       sync.Mutex
	closed   bool
	done     chan struct{}
	closeErr error
	work     sync.WaitGroup // Downloads, asset-lock users and open-file leases.
	locks    map[string]*offlineAssetLock
	leases   map[string]int
	stages   map[*offlineStage]bool // True after rename; discard must not unlink audio.
}

func newOfflineCache(directory string, limit int64) (*offlineCache, error) {
	if !transcodeSupported {
		return nil, &coreHTTPError{503, "이 환경에서는 원격 오프라인 보관을 지원하지 않습니다."}
	}
	if limit <= 0 || directory == "" {
		return nil, offlinePrepareFailure()
	}
	dir, err := transcodeDirectory(directory)
	if err != nil {
		return nil, offlinePrepareFailure()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cache := &offlineCache{directory: dir, free: transcodeFree, limit: limit, ctx: ctx, cancel: cancel,
		parallel: make(chan struct{}, 2), done: make(chan struct{}), locks: make(map[string]*offlineAssetLock),
		leases: make(map[string]int), stages: make(map[*offlineStage]bool)}
	if err := cache.startup(); err != nil {
		cache.close()
		return nil, err
	}
	return cache, nil
}

// This directory has one process owner. Unlike Python's cache, a new instance
// removes checked partial files left by its terminated predecessor; callers
// must never create two live caches sharing this directory.
func (c *offlineCache) startup() error {
	entries, err := transcodeEntries(c.directory)
	if err != nil {
		return offlinePrepareFailure()
	}
	for _, entry := range entries {
		if !offlinePart.MatchString(entry.Name()) {
			continue
		}
		file, err := transcodeOpen(c.directory, entry.Name(), os.O_RDONLY)
		if err != nil {
			continue
		}
		file.Close()
		if err := transcodeUnlink(c.directory, entry.Name()); err != nil {
			return offlinePrepareFailure()
		}
	}
	return c.trim("")
}

func (c *offlineCache) requestContext(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(c.ctx, cancel)
	if c.ctx.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}

func (c *offlineCache) lock(parent context.Context, asset string) (func(), error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, offlineClosedFailure()
	}
	lock := c.locks[asset]
	if lock == nil {
		lock = &offlineAssetLock{slot: make(chan struct{}, 1)}
		c.locks[asset] = lock
	}
	lock.users++
	c.work.Add(1)
	c.mu.Unlock()
	ctx, cancel := c.requestContext(parent)
	acquired := false
	var once sync.Once
	release := func() {
		once.Do(func() {
			cancel()
			if acquired {
				<-lock.slot
			}
			c.mu.Lock()
			lock.users--
			if lock.users == 0 {
				delete(c.locks, asset)
			}
			c.mu.Unlock()
			c.work.Done()
		})
	}
	select {
	case lock.slot <- struct{}{}:
		acquired = true
	case <-ctx.Done():
	case <-c.ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	if err := c.ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// Return a checked, rewound descriptor. The caller must discard the stage after
// its DB checks and publish attempt, including after a successful publication.
func (c *offlineCache) download(parent context.Context, source *remoteMedia) (*offlineStage, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, offlineClosedFailure()
	}
	c.work.Add(1)
	c.mu.Unlock()
	defer c.work.Done()
	ctx, release := c.requestContext(parent)
	defer release()
	select {
	case c.parallel <- struct{}{}:
		defer func() { <-c.parallel }()
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// AfterFunc forwards cancellation asynchronously. A queued caller can win
	// a newly freed slot before its child context observes cache shutdown.
	if err := c.ctx.Err(); err != nil {
		return nil, err
	}
	if source == nil {
		return nil, offlinePrepareFailure()
	}
	available, err := c.free(c.directory)
	if err != nil {
		return nil, offlinePrepareFailure()
	}
	if available < offlineSpaceReserve {
		return nil, offlineSpaceFailure()
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, offlinePrepareFailure()
	}
	name := hex.EncodeToString(token[:]) + ".part"
	file, err := transcodeOpen(c.directory, name, os.O_CREATE|os.O_EXCL|os.O_RDWR)
	if err != nil {
		return nil, offlinePrepareFailure()
	}
	keep := false
	defer func() {
		if !keep {
			offlineRemoveStage(c.directory, file, name)
		}
	}()
	transfer, cancel := context.WithTimeout(ctx, offlineDownloadTimeout)
	defer cancel()
	sink := &offlineSink{ctx: transfer, file: file, directory: c.directory, limit: c.limit, free: c.free, digest: sha256.New()}
	err = source.feed(transfer, sink) // remoteMediaCopy uses a bounded 64 KiB buffer.
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	if c.ctx.Err() != nil {
		return nil, context.Canceled
	}
	if transfer.Err() != nil {
		if errors.Is(transfer.Err(), context.DeadlineExceeded) {
			return nil, &coreHTTPError{504, "원격 원본 준비 시간이 초과됐습니다."}
		}
		return nil, transfer.Err()
	}
	if sink.err != nil {
		return nil, sink.err // feed deliberately generalizes writer errors.
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		var contract *coreHTTPError
		if errors.As(err, &contract) {
			return nil, contract
		}
		var remote *mediaFailure
		if errors.As(err, &remote) && remote.message != "원격 음악 서버와 통신하지 못했습니다." {
			return nil, &coreHTTPError{remote.status, remote.message}
		}
		return nil, offlinePrepareFailure()
	}
	if sink.size == 0 {
		return nil, &coreHTTPError{502, "원격 음악 서버가 빈 원본을 보냈습니다."}
	}
	if err := file.Sync(); err != nil {
		return nil, offlinePrepareFailure()
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, offlinePrepareFailure()
	}
	stage := &offlineStage{file: file, name: name, digest: hex.EncodeToString(sink.digest.Sum(nil)), size: sink.size}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.stages[stage] = false
	keep = true
	return stage, nil
}

type offlineSink struct {
	ctx                    context.Context
	file, directory        *os.File
	limit, size, nextSpace int64
	free                   func(*os.File) (uint64, error)
	digest                 hash.Hash
	err                    error
}

func (s *offlineSink) Write(data []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	if s.err = s.ctx.Err(); s.err != nil {
		return 0, s.err
	}
	if int64(len(data)) > s.limit-s.size {
		s.err = offlineBudgetFailure()
		return 0, s.err
	}
	nextSize := s.size + int64(len(data))
	if nextSize >= s.nextSpace {
		free, err := s.free(s.directory)
		if err != nil {
			s.err = offlinePrepareFailure()
		} else if free < offlineSpaceReserve {
			s.err = offlineSpaceFailure()
		}
		if s.err != nil {
			return 0, s.err
		}
		s.nextSpace = nextSize + offlineSpacePeriod // Input is also bounded to 16 GiB.
	}
	n, err := s.file.Write(data)
	if n > 0 {
		s.size += int64(n)
		_, _ = s.digest.Write(data[:n])
	}
	if err != nil || n != len(data) {
		s.err = offlinePrepareFailure()
	}
	return n, s.err
}

func (s *offlineSink) Close() error { return nil }

// Only unlink the exclusively created inode, never a substituted entry. The
// private directory and cache mutex serialize publication/cleanup in this app.
func offlineRemoveStage(directory, file *os.File, name string) {
	if offlinePart.MatchString(name) && offlineSameFile(directory, name, file) {
		_ = transcodeUnlink(directory, name)
	}
	_ = file.Close()
}

func offlineSameFile(directory *os.File, name string, file *os.File) bool {
	if file == nil {
		return false
	}
	existing, err := transcodeOpen(directory, name, os.O_RDONLY)
	if err != nil {
		return false
	}
	defer existing.Close()
	a, errA := file.Stat()
	b, errB := existing.Stat()
	return errA == nil && errB == nil && os.SameFile(a, b)
}

func (c *offlineCache) discard(stage *offlineStage) {
	if stage == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	published, present := c.stages[stage]
	if !present {
		return
	}
	if published {
		_ = stage.file.Close()
	} else {
		offlineRemoveStage(c.directory, stage.file, stage.name)
	}
	delete(c.stages, stage)
}

func (c *offlineCache) publish(stage *offlineStage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return offlineClosedFailure()
	}
	published, present := c.stages[stage]
	if !present || stage == nil || !offlinePart.MatchString(stage.name) || !offlineDigest.MatchString(stage.digest) || stage.size <= 0 {
		return offlinePrepareFailure()
	}
	if published {
		return nil
	}
	if !offlineSameFile(c.directory, stage.name, stage.file) {
		return offlinePrepareFailure()
	}
	info, err := stage.file.Stat()
	if err != nil || info.Size() != stage.size {
		return offlinePrepareFailure()
	}
	destination := stage.digest + ".audio"
	if existing, err := transcodeOpen(c.directory, destination, os.O_RDONLY); err == nil {
		existing.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return offlinePrepareFailure()
	}
	if err := offlineRename(c.directory, stage.name, destination); err != nil {
		return offlinePrepareFailure()
	}
	c.stages[stage] = true
	if err := offlinePublishSync(c.directory, stage.file); err != nil {
		return offlinePrepareFailure()
	}
	return nil
}

func (c *offlineCache) open(digest string, size int64) (*os.File, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, nil, offlineClosedFailure()
	}
	if !offlineDigest.MatchString(digest) || size <= 0 {
		return nil, nil, offlinePrepareFailure()
	}
	// Registration precedes the filesystem open and cannot race trim.
	c.leases[digest]++
	file, err := transcodeOpen(c.directory, digest+".audio", os.O_RDONLY)
	if err == nil {
		info, statErr := file.Stat()
		if statErr != nil || info.Size() != size || transcodeTouch(file, time.Now()) != nil {
			file.Close()
			file = nil
			err = os.ErrInvalid
		}
	}
	if err != nil {
		c.leases[digest]--
		if c.leases[digest] == 0 {
			delete(c.leases, digest)
		}
		return nil, nil, offlinePrepareFailure()
	}
	c.work.Add(1)
	var once sync.Once
	release := func() {
		once.Do(func() {
			c.mu.Lock()
			file.Close()
			c.leases[digest]--
			if c.leases[digest] == 0 {
				delete(c.leases, digest)
			}
			c.mu.Unlock()
			c.work.Done()
		})
	}
	return file, release, nil
}

func (c *offlineCache) trim(protected string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return offlineClosedFailure()
	}
	entries, err := transcodeEntries(c.directory)
	if err != nil {
		return offlinePrepareFailure()
	}
	type entry struct {
		digest string
		size   int64
		mtime  time.Time
	}
	files := []entry{}
	total := new(big.Int)
	for _, candidate := range entries {
		digest, suffix := strings.CutSuffix(candidate.Name(), ".audio")
		if !suffix || !offlineDigest.MatchString(digest) {
			continue
		}
		file, err := transcodeOpen(c.directory, candidate.Name(), os.O_RDONLY)
		if err != nil {
			continue // Never touch hostile links or special files.
		}
		info, err := file.Stat()
		file.Close()
		if err != nil || info.Size() < 0 {
			return offlinePrepareFailure()
		}
		files = append(files, entry{digest, info.Size(), info.ModTime()})
		total.Add(total, big.NewInt(info.Size()))
	}
	sort.Slice(files, func(i, j int) bool {
		a, b := files[i], files[j]
		if !a.mtime.Equal(b.mtime) {
			return a.mtime.Before(b.mtime)
		}
		if a.size != b.size {
			return a.size < b.size
		}
		return a.digest < b.digest
	})
	limit := big.NewInt(c.limit)
	for _, file := range files {
		if total.Cmp(limit) <= 0 {
			break
		}
		if file.digest == protected || c.leases[file.digest] > 0 {
			continue
		}
		if err := transcodeUnlink(c.directory, file.digest+".audio"); err != nil {
			return offlinePrepareFailure()
		}
		total.Sub(total, big.NewInt(file.size))
	}
	return nil
}

func (c *offlineCache) close() error {
	c.mu.Lock()
	if c.closed {
		done := c.done
		c.mu.Unlock()
		<-done
		return c.closeErr
	}
	c.closed = true
	c.cancel()
	c.mu.Unlock()
	c.work.Wait()
	c.mu.Lock()
	for stage, published := range c.stages {
		if published {
			stage.file.Close()
		} else {
			offlineRemoveStage(c.directory, stage.file, stage.name)
		}
		delete(c.stages, stage)
	}
	if err := c.directory.Close(); err != nil {
		c.closeErr = offlinePrepareFailure()
	}
	close(c.done)
	c.mu.Unlock()
	return c.closeErr
}
