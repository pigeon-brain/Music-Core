package main

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func autoDJSchedulerStarted(t *testing.T, started chan string, want ...string) {
	t.Helper()
	synctest.Wait()
	got := []string{}
	for {
		select {
		case id := <-started:
			got = append(got, id)
		default:
			sort.Strings(got)
			sort.Strings(want)
			if len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
				t.Fatalf("started=%v want=%v", got, want)
			}
			return
		}
	}
}

func TestPlaybackAutoDJSchedulerLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var lists atomic.Int32
		scheduler := newPlaybackAutoDJScheduler(context.Background(), func(context.Context) ([]string, error) {
			lists.Add(1)
			return nil, nil
		}, func(context.Context, string) (time.Duration, error) {
			t.Error("empty candidate list launched a fill")
			return 0, nil
		})
		defer scheduler.close()
		time.Sleep(10 * time.Second)
		if lists.Load() != 0 {
			t.Fatal("constructor started polling")
		}
		scheduler.start()
		scheduler.start()
		synctest.Wait()
		time.Sleep(2*time.Second - time.Nanosecond)
		synctest.Wait()
		if lists.Load() != 0 {
			t.Fatal("poll ran before two seconds")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if lists.Load() != 1 {
			t.Fatal("first poll missing or duplicate start created another loop")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if lists.Load() != 2 {
			t.Fatal("second poll missing")
		}
		scheduler.close()
		scheduler.start()
		if err := scheduler.dispatch(); !errors.Is(err, context.Canceled) {
			t.Fatal("dispatch after close did not reject work")
		}
		time.Sleep(10 * time.Second)
		if lists.Load() != 2 {
			t.Fatal("scheduler resurrected after close")
		}
	})
}

func TestPlaybackAutoDJSchedulerBoundedFairness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan string, 20)
		gates := map[string]chan struct{}{"a": make(chan struct{}), "b": make(chan struct{}), "c": make(chan struct{}), "d": make(chan struct{})}
		var active, peak atomic.Int32
		var scheduler *playbackAutoDJScheduler
		scheduler = newPlaybackAutoDJScheduler(context.Background(), func(context.Context) ([]string, error) {
			scheduler.reset("unused") // No scheduler mutex may be held in list.
			return []string{"a", "a", "b", "c", "d"}, nil
		}, func(ctx context.Context, id string) (time.Duration, error) {
			scheduler.reset("unused") // No scheduler mutex may be held in fill.
			count := active.Add(1)
			defer active.Add(-1)
			for previous := peak.Load(); count > previous; previous = peak.Load() {
				if peak.CompareAndSwap(previous, count) {
					break
				}
			}
			started <- id
			select {
			case <-gates[id]:
				return 0, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		})
		defer scheduler.close()
		if err := scheduler.dispatch(); err != nil {
			t.Fatal(err)
		}
		autoDJSchedulerStarted(t, started, "a", "b")
		var callers sync.WaitGroup
		for range 40 {
			callers.Go(func() {
				if err := scheduler.dispatch(); err != nil {
					t.Error(err)
				}
			})
		}
		callers.Wait()
		autoDJSchedulerStarted(t, started)
		close(gates["a"])
		close(gates["b"])
		autoDJSchedulerStarted(t, started) // No queued c/d jobs start on completion.
		time.Sleep(time.Second)
		_ = scheduler.dispatch()
		autoDJSchedulerStarted(t, started, "c", "d")
		close(gates["c"])
		close(gates["d"])
		autoDJSchedulerStarted(t, started)
		time.Sleep(time.Second)
		_ = scheduler.dispatch()
		autoDJSchedulerStarted(t, started, "a", "b")
		if peak.Load() != 2 {
			t.Fatalf("peak workers=%d", peak.Load())
		}
	})
}

func TestPlaybackAutoDJSchedulerPollAfterSlowList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var lists atomic.Int32
		scheduler := newPlaybackAutoDJScheduler(context.Background(), func(ctx context.Context) ([]string, error) {
			lists.Add(1)
			select {
			case <-time.After(5 * time.Second):
				return nil, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}, nil)
		defer scheduler.close()
		scheduler.start()
		synctest.Wait()
		time.Sleep(7 * time.Second) // Two seconds before polling, five in the list.
		synctest.Wait()
		if lists.Load() != 1 {
			t.Fatal("slow list accumulated an immediate extra poll")
		}
		time.Sleep(2*time.Second - time.Nanosecond)
		synctest.Wait()
		if lists.Load() != 1 {
			t.Fatal("next poll ran less than two seconds after listing finished")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if lists.Load() != 2 {
			t.Fatal("next poll missing after slow list")
		}
	})
}

func TestPlaybackAutoDJSchedulerBackoff(t *testing.T) {
	for _, scenario := range []struct {
		name  string
		delay time.Duration
		err   error
		panic bool
		want  time.Duration
	}{
		{"filled", 2 * time.Second, nil, false, 2 * time.Second},
		{"not-due", 0, nil, false, 0},
		{"error", time.Second, errors.New("synthetic failure"), false, 30 * time.Second},
		{"panic", 0, nil, true, 30 * time.Second},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var fills atomic.Int32
				scheduler := newPlaybackAutoDJScheduler(context.Background(), func(context.Context) ([]string, error) {
					return []string{"session"}, nil
				}, func(context.Context, string) (time.Duration, error) {
					fills.Add(1)
					time.Sleep(5 * time.Second)
					if scenario.panic {
						panic("synthetic panic")
					}
					return scenario.delay, scenario.err
				})
				scheduler.now = func() time.Time { return time.Now().Add(7 * time.Hour) }
				defer scheduler.close()
				_ = scheduler.dispatch()
				synctest.Wait()
				time.Sleep(5 * time.Second)
				synctest.Wait()
				scheduler.mu.Lock()
				due, hasDue := scheduler.retryAfter["session"]
				scheduler.mu.Unlock()
				if scenario.want == 0 {
					if hasDue {
						t.Fatal("no-refill result created a backoff")
					}
				} else {
					if !hasDue || !due.Equal(scheduler.now().Add(scenario.want)) {
						t.Fatalf("backoff was not measured from completion: %v", due)
					}
					time.Sleep(scenario.want - time.Nanosecond)
					_ = scheduler.dispatch()
					synctest.Wait()
					if fills.Load() != 1 {
						t.Fatal("retry ran early")
					}
					time.Sleep(time.Nanosecond)
				}
				_ = scheduler.dispatch()
				synctest.Wait()
				if fills.Load() != 2 {
					t.Fatal("retry did not run at the inclusive due boundary")
				}
			})
		})
	}
}

func TestPlaybackAutoDJSchedulerResetPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fills atomic.Int32
		started := make(chan string, 4)
		scheduler := newPlaybackAutoDJScheduler(context.Background(), func(context.Context) ([]string, error) {
			return []string{"session"}, nil
		}, func(ctx context.Context, id string) (time.Duration, error) {
			started <- id
			if fills.Add(1) == 1 {
				return 0, errors.New("synthetic error")
			}
			<-ctx.Done()
			return 0, ctx.Err()
		})
		defer scheduler.close()
		_ = scheduler.dispatch()
		autoDJSchedulerStarted(t, started, "session")
		scheduler.reset("session")
		autoDJSchedulerStarted(t, started)
		_ = scheduler.dispatch()
		autoDJSchedulerStarted(t, started, "session")
		scheduler.reset("session")
		_ = scheduler.dispatch()
		autoDJSchedulerStarted(t, started)
		if fills.Load() != 2 {
			t.Fatal("reset removed the pending guard")
		}
	})
}

func TestPlaybackAutoDJSchedulerEligibilityPruning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ids := []string{"a", "b"}
		started := make(chan string, 8)
		gates := map[string]chan struct{}{"a": make(chan struct{}), "b": make(chan struct{}), "c": make(chan struct{})}
		scheduler := newPlaybackAutoDJScheduler(context.Background(), func(context.Context) ([]string, error) {
			return ids, nil
		}, func(ctx context.Context, id string) (time.Duration, error) {
			started <- id
			select {
			case <-gates[id]:
				return 30 * time.Second, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		})
		defer scheduler.close()
		_ = scheduler.dispatch()
		autoDJSchedulerStarted(t, started, "a", "b")
		scheduler.mu.Lock()
		scheduler.retryAfter["stale"] = time.Now().Add(time.Hour)
		scheduler.lastAttempt["stale"] = time.Now()
		scheduler.mu.Unlock()
		ids = []string{"c"}
		_ = scheduler.dispatch()
		autoDJSchedulerStarted(t, started)
		scheduler.mu.Lock()
		pending, retries, attempts := len(scheduler.pending), len(scheduler.retryAfter), len(scheduler.lastAttempt)
		scheduler.mu.Unlock()
		if pending != 2 || retries != 0 || attempts != 0 {
			t.Fatal("noneligible bookkeeping or running duplicate guards pruned incorrectly")
		}
		ids = []string{"a", "c"}
		_ = scheduler.dispatch()
		autoDJSchedulerStarted(t, started)
		close(gates["b"])
		autoDJSchedulerStarted(t, started)
		scheduler.mu.Lock()
		_, resurrected := scheduler.retryAfter["b"]
		scheduler.mu.Unlock()
		if resurrected {
			t.Fatal("completion resurrected noneligible bookkeeping")
		}
		_ = scheduler.dispatch()
		autoDJSchedulerStarted(t, started, "c")
	})
}

func TestPlaybackAutoDJSchedulerListFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failure := errors.New("synthetic DB failure")
		mode := "ok"
		started := make(chan string, 4)
		scheduler := newPlaybackAutoDJScheduler(context.Background(), func(context.Context) ([]string, error) {
			switch mode {
			case "error":
				return nil, failure
			case "panic":
				panic("synthetic list panic")
			}
			return []string{"a", "b"}, nil
		}, func(ctx context.Context, id string) (time.Duration, error) {
			started <- id
			<-ctx.Done()
			return 0, ctx.Err()
		})
		defer scheduler.close()
		_ = scheduler.dispatch()
		autoDJSchedulerStarted(t, started, "a", "b")
		scheduler.mu.Lock()
		scheduler.retryAfter["keep"] = time.Now().Add(time.Hour)
		scheduler.lastAttempt["keep"] = time.Now()
		scheduler.mu.Unlock()
		mode = "error"
		if err := scheduler.dispatch(); !errors.Is(err, failure) {
			t.Fatalf("database error not propagated: %v", err)
		}
		mode = "panic"
		if err := scheduler.dispatch(); err == nil {
			t.Fatal("list panic did not become a dispatch error")
		}
		scheduler.mu.Lock()
		preserved := len(scheduler.pending) == 2 && len(scheduler.retryAfter) == 1 && len(scheduler.lastAttempt) == 3 && len(scheduler.eligible) == 2
		scheduler.mu.Unlock()
		if !preserved {
			t.Fatal("failed list destroyed previous bookkeeping")
		}
		mode = "ok"
		if err := scheduler.dispatch(); err != nil {
			t.Fatal("failed dispatch left its gate closed")
		}
		autoDJSchedulerStarted(t, started)
	})
}

func TestPlaybackAutoDJSchedulerCloseWaitsForList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		dispatched, closed := make(chan error, 1), make(chan struct{})
		var fills atomic.Int32
		scheduler := newPlaybackAutoDJScheduler(context.Background(), func(ctx context.Context) ([]string, error) {
			close(entered)
			<-ctx.Done()
			close(canceled)
			<-release
			return []string{"a"}, nil
		}, func(context.Context, string) (time.Duration, error) {
			fills.Add(1)
			return 0, nil
		})
		go func() { dispatched <- scheduler.dispatch() }()
		<-entered
		if err := scheduler.dispatch(); err != nil {
			t.Fatal(err)
		}
		scheduler.reset("a")
		go func() { scheduler.close(); close(closed) }()
		<-canceled
		synctest.Wait()
		select {
		case <-closed:
			t.Error("close returned while candidate listing was active")
		default:
		}
		close(release)
		<-closed
		if err := <-dispatched; !errors.Is(err, context.Canceled) || fills.Load() != 0 {
			t.Fatal("canceled list launched work")
		}
	})
}

func TestPlaybackAutoDJSchedulerCancelAndConcurrentClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parent, cancel := context.WithCancel(context.Background())
		defer cancel()
		started, canceled := make(chan string, 2), make(chan string, 2)
		release := make(chan struct{})
		closed := make(chan struct{}, 2)
		scheduler := newPlaybackAutoDJScheduler(parent, func(context.Context) ([]string, error) {
			return []string{"a", "b", "c"}, nil
		}, func(ctx context.Context, id string) (time.Duration, error) {
			started <- id
			<-ctx.Done()
			canceled <- id
			<-release
			return 30 * time.Second, nil
		})
		_ = scheduler.dispatch()
		autoDJSchedulerStarted(t, started, "a", "b")
		cancel()
		autoDJSchedulerStarted(t, canceled, "a", "b")
		for range 2 {
			go func() { scheduler.close(); closed <- struct{}{} }()
		}
		synctest.Wait()
		if len(closed) != 0 {
			t.Error("close returned before workers released resources")
		}
		scheduler.reset("a")
		scheduler.start()
		if err := scheduler.dispatch(); !errors.Is(err, context.Canceled) {
			t.Error("canceled scheduler accepted dispatch")
		}
		close(release)
		<-closed
		<-closed
		scheduler.mu.Lock()
		empty := len(scheduler.pending)+len(scheduler.retryAfter)+len(scheduler.lastAttempt)+len(scheduler.eligible) == 0
		scheduler.mu.Unlock()
		if !empty {
			t.Fatal("completion repopulated closed scheduler state")
		}
		autoDJSchedulerStarted(t, started)
	})
}
