package main

import (
	"context"
	"sync"
	"time"
)

const (
	scanRootOpenLimit   = 4
	scanRootOpenTimeout = 2 * time.Second
)

// Scan filesystem ownership. The registered root is already canonicalized at
// registration; never resolve it against the filesystem to decide scheduling.
type scanRootOpens struct {
	mu       sync.Mutex
	inflight map[string]struct{}
	// Tests substitute a stalled filesystem open without blocking the host.
	openRoot   func(string, func() (*scanLocalRoot, error)) (*scanLocalRoot, error)
	beforeRead func(string)
	validation func(string, func() error) error
	readIdle   time.Duration
}

func (s *scanRootOpens) availability() ([]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.inflight))
	for root := range s.inflight {
		keys = append(keys, root)
	}
	return keys, len(keys) < scanRootOpenLimit
}

type scanRootOpenResult struct {
	root     *scanLocalRoot
	err      error
	accepted chan bool
}

func (r scanRootOpenResult) take(ctx context.Context) (*scanLocalRoot, error) {
	if err := ctx.Err(); err != nil {
		r.accepted <- false
		return nil, err
	}
	r.accepted <- true
	return r.root, r.err
}

func deliverScanRootOpen(ctx context.Context, ready chan<- scanRootOpenResult, root *scanLocalRoot, err error) {
	result := scanRootOpenResult{root: root, err: err, accepted: make(chan bool, 1)}
	select {
	case ready <- result:
		if <-result.accepted {
			return
		}
	case <-ctx.Done():
	}
	root.close()
}

func (s *scanRootOpens) open(parent context.Context, key string, openRoot func() (*scanLocalRoot, error)) (*scanLocalRoot, error) {
	ctx, cancel := context.WithTimeout(parent, scanRootOpenTimeout)
	defer cancel()
	if err := s.reserve(ctx, key); err != nil {
		return nil, err
	}
	// The helper retains ownership until the caller accepts the result.
	ready := make(chan scanRootOpenResult)
	go func() {
		defer s.release(key)
		root, err := s.probe(key, openRoot)
		deliverScanRootOpen(ctx, ready, root, err)
	}()
	select {
	case got := <-ready:
		return got.take(ctx)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *scanRootOpens) reserve(ctx context.Context, key string) error {
	s.mu.Lock()
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return err
	}
	if _, busy := s.inflight[key]; busy || len(s.inflight) >= scanRootOpenLimit {
		s.mu.Unlock()
		// Worker dispatch excludes occupied roots before claiming a job.
		return scanCategorize(scanInternal, scanValueError("스캔 저장소 확인 작업을 시작하지 못했습니다."))
	}
	if s.inflight == nil {
		s.inflight = make(map[string]struct{})
	}
	s.inflight[key] = struct{}{}
	s.mu.Unlock()

	return nil
}

func (s *scanRootOpens) release(key string) {
	s.mu.Lock()
	delete(s.inflight, key)
	s.mu.Unlock()
}

func (s *scanRootOpens) probe(key string, openRoot func() (*scanLocalRoot, error)) (*scanLocalRoot, error) {
	if s.openRoot != nil {
		return s.openRoot(key, openRoot)
	}
	return openRoot()
}
