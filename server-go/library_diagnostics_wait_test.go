package main

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestLibraryRootCheckRetainsSlotAndSharesByIdentity(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	var calls atomic.Int32
	checks := libraryRootChecks{limit: 1, probe: func(root, identity string) (string, bool) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			return "unreachable", false
		}
		return "accessible", true
	}}
	cancelled, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	first := make(chan string, 1)
	go func() {
		state, _ := checks.wait(cancelled, "/synthetic", "identity-a")
		first <- state
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("probe did not start")
	}
	cancelFirst()
	if state := <-first; state != "check_timeout" {
		t.Fatalf("cancelled waiter = %s", state)
	}
	for _, key := range []libraryRootCheckKey{{"/different", "identity-a"}, {"/synthetic", "identity-b"}} {
		if state, _ := checks.wait(context.Background(), key.root, key.identity); state != "check_busy" {
			t.Fatalf("distinct root/identity bypassed occupied slot: %s", state)
		}
	}
	if state, _ := checks.wait(context.Background(), "navidrome:fixture", ""); state != "remote" {
		t.Fatalf("remote status was blocked by local slot: %s", state)
	}

	same, cancelSame := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelSame()
	if state, _ := checks.wait(same, "/synthetic", "identity-a"); state != "check_timeout" {
		t.Fatalf("same key did not share occupied probe: %s", state)
	}
	if count := calls.Load(); count != 1 {
		t.Fatalf("spawned %d probes before original syscall returned", count)
	}
	checks.mu.Lock()
	original := checks.inflight[libraryRootCheckKey{"/synthetic", "identity-a"}]
	checks.mu.Unlock()
	close(release)
	select {
	case <-original.done:
	case <-time.After(time.Second):
		t.Fatal("original probe did not release its slot")
	}
	if state, verify := checks.wait(context.Background(), "/synthetic", "identity-a"); state != "accessible" || !verify {
		t.Fatalf("recovery returned stale result %s %t", state, verify)
	}
	if count := calls.Load(); count != 2 {
		t.Fatalf("recovery made %d calls", count)
	}
}

func TestLibraryRootCheckAlreadyCancelledDoesNotStart(t *testing.T) {
	checks := libraryRootChecks{limit: 1, probe: func(string, string) (string, bool) {
		t.Error("cancelled request started a probe")
		return "accessible", false
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if state, verify := checks.wait(ctx, "/synthetic", "identity"); state != "check_timeout" || verify {
		t.Fatalf("cancelled request returned %s %t", state, verify)
	}
	if len(checks.inflight) != 0 {
		t.Fatal("cancelled request reserved a slot")
	}
}

func TestLibraryRootCheckOwnDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		defer close(release)
		checks := libraryRootChecks{limit: 1, probe: func(string, string) (string, bool) {
			close(started)
			<-release
			return "accessible", true
		}}
		before := time.Now()
		if state, verify := checks.wait(context.Background(), "/synthetic", "identity"); state != "check_timeout" || verify {
			t.Fatalf("deadline returned %s %t", state, verify)
		}
		<-started
		if elapsed := time.Since(before); elapsed != 2*time.Second {
			t.Fatalf("own deadline took %s", elapsed)
		}
		if state, _ := checks.wait(context.Background(), "/other", "identity"); state != "check_busy" {
			t.Fatalf("timed out probe released its slot: %s", state)
		}
	})
}

func TestLibraryRootCheckConcurrentWaitersShareResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		var calls atomic.Int32
		checks := libraryRootChecks{limit: 1, probe: func(string, string) (string, bool) {
			if calls.Add(1) == 1 {
				close(started)
			}
			<-release
			return "accessible", true
		}}
		type result struct {
			state  string
			verify bool
		}
		const count = 8
		results := make(chan result, count)
		for i := 0; i < count; i++ {
			go func() {
				state, verify := checks.wait(context.Background(), "/synthetic", "identity")
				results <- result{state, verify}
			}()
		}
		<-started
		// Wait until every waiter has reached its channel select before letting
		// the shared probe return.
		synctest.Wait()
		close(release)
		for i := 0; i < count; i++ {
			if got := <-results; got != (result{"accessible", true}) {
				t.Errorf("waiter got %+v", got)
			}
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("%d waiters ran %d probes", count, got)
		}
	})
}
