package main

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"
)

const playbackAutoDJPollInterval = 2 * time.Second

// Mirrors core.autodj.AutoDJ's two-worker dispatch policy. Only actively running
// jobs occupy pending; there is no executor queue. The callbacks own session
// eligibility, authorization, refill CAS, and the successful-fill delay (2s).
type playbackAutoDJScheduler struct {
	ctx    context.Context
	cancel context.CancelFunc
	list   func(context.Context) ([]string, error)
	fill   func(context.Context, string) (time.Duration, error)
	now    func() time.Time // Set before starting or dispatching, never concurrently.

	mu          sync.Mutex
	jobs        sync.WaitGroup
	started     bool
	closed      bool
	dispatching bool
	pending     map[string]bool
	eligible    map[string]bool
	retryAfter  map[string]time.Time
	lastAttempt map[string]time.Time
}

// Construction does not start a goroutine or invoke either callback.
func newPlaybackAutoDJScheduler(parent context.Context, list func(context.Context) ([]string, error),
	fill func(context.Context, string) (time.Duration, error)) *playbackAutoDJScheduler {
	ctx, cancel := context.WithCancel(parent)
	return &playbackAutoDJScheduler{
		ctx: ctx, cancel: cancel, list: list, fill: fill, now: time.Now,
		pending: make(map[string]bool), eligible: make(map[string]bool),
		retryAfter: make(map[string]time.Time), lastAttempt: make(map[string]time.Time),
	}
}

func (scheduler *playbackAutoDJScheduler) start() {
	scheduler.mu.Lock()
	if scheduler.started || scheduler.closed || scheduler.ctx.Err() != nil {
		scheduler.mu.Unlock()
		return
	}
	scheduler.started = true
	scheduler.jobs.Add(1)
	scheduler.mu.Unlock()
	go func() {
		defer scheduler.jobs.Done()
		timer := time.NewTimer(playbackAutoDJPollInterval)
		defer timer.Stop()
		for {
			select {
			case <-scheduler.ctx.Done():
				return
			case <-timer.C:
				// A failed list is retried on the next poll without touching output.
				_ = scheduler.dispatch()
				// Python waits two seconds after dispatch returns; a slow list must
				// not accumulate ticker events and trigger an immediate extra poll.
				timer.Reset(playbackAutoDJPollInterval)
			}
		}
	}()
}

func (scheduler *playbackAutoDJScheduler) dispatch() (err error) {
	scheduler.mu.Lock()
	if scheduler.closed || scheduler.ctx.Err() != nil {
		scheduler.mu.Unlock()
		return context.Canceled
	}
	if scheduler.dispatching {
		scheduler.mu.Unlock()
		return nil
	}
	scheduler.dispatching = true
	scheduler.jobs.Add(1)
	scheduler.mu.Unlock()
	defer func() {
		scheduler.mu.Lock()
		scheduler.dispatching = false
		scheduler.mu.Unlock()
		scheduler.jobs.Done()
	}()
	ids, err := func() (ids []string, err error) {
		defer func() {
			// Never log a panic value containing private callback information.
			if recover() != nil {
				err = errors.New("AutoDJ candidate listing failed")
			}
		}()
		return scheduler.list(scheduler.ctx)
	}()
	if err != nil {
		return err
	}
	scheduler.mu.Lock()
	if scheduler.closed || scheduler.ctx.Err() != nil {
		scheduler.mu.Unlock()
		return context.Canceled
	}
	eligible := make(map[string]bool, len(ids))
	order := make([]string, 0, len(ids))
	for _, id := range ids {
		if !eligible[id] {
			eligible[id] = true
			order = append(order, id)
		}
	}
	scheduler.eligible = eligible
	for id := range scheduler.retryAfter {
		if !eligible[id] {
			delete(scheduler.retryAfter, id)
		}
	}
	for id := range scheduler.lastAttempt {
		if !eligible[id] {
			delete(scheduler.lastAttempt, id)
		}
	}
	// Keep pending even if a session disappeared from the latest DB result.
	// Removing that guard would allow a second fill when it becomes eligible again.
	now := scheduler.now()
	sort.SliceStable(order, func(i, j int) bool {
		return scheduler.lastAttempt[order[i]].Before(scheduler.lastAttempt[order[j]])
	})
	launch := make([]string, 0, 2)
	for _, id := range order {
		if len(scheduler.pending) >= 2 {
			break
		}
		if scheduler.pending[id] || scheduler.retryAfter[id].After(now) {
			continue
		}
		scheduler.pending[id] = true
		scheduler.lastAttempt[id] = scheduler.now()
		scheduler.jobs.Add(1)
		launch = append(launch, id)
	}
	scheduler.mu.Unlock()
	for _, id := range launch {
		go scheduler.runFill(id)
	}
	return nil
}

func (scheduler *playbackAutoDJScheduler) runFill(id string) {
	delay := time.Duration(0)
	defer func() {
		if recover() != nil {
			delay = 30 * time.Second
		}
		scheduler.mu.Lock()
		delete(scheduler.pending, id)
		if !scheduler.closed && scheduler.ctx.Err() == nil && scheduler.eligible[id] {
			if delay > 0 {
				scheduler.retryAfter[id] = scheduler.now().Add(delay)
			} else {
				delete(scheduler.retryAfter, id)
			}
		}
		scheduler.mu.Unlock()
		scheduler.jobs.Done()
	}()
	if scheduler.ctx.Err() != nil {
		return
	}
	var err error
	delay, err = scheduler.fill(scheduler.ctx, id)
	if err != nil {
		delay = 30 * time.Second
	}
}

// Configure clears the current cooldown; pending work retains its duplicate
// guard and no new work is launched until a subsequent dispatch.
func (scheduler *playbackAutoDJScheduler) reset(sessionID string) {
	scheduler.mu.Lock()
	delete(scheduler.retryAfter, sessionID)
	scheduler.mu.Unlock()
}

// No WaitGroup additions are possible after closed is set under mu. Callbacks
// receive cancellation; close waits for their return, including an active list.
func (scheduler *playbackAutoDJScheduler) close() {
	scheduler.mu.Lock()
	scheduler.closed = true
	scheduler.cancel()
	clear(scheduler.eligible)
	clear(scheduler.retryAfter)
	clear(scheduler.lastAttempt)
	scheduler.mu.Unlock()
	scheduler.jobs.Wait()
}
