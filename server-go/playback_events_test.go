package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

//go:embed playback_events_fixture.json
var playbackEventsFixtures []byte

type playbackEventFixtureOperation struct {
	Op     string         `json:"op"`
	Owner  string         `json:"owner"`
	View   map[string]any `json:"view"`
	Count  int            `json:"count"`
	Prefix string         `json:"prefix"`
}

func TestPlaybackEventsPythonFixtures(t *testing.T) {
	var fixture struct {
		Cases []struct {
			Name   string
			Owners []string
			Steps  []struct {
				Operations  []playbackEventFixtureOperation
				Queues      map[string][]*string
				Views       int
				Subscribers int
				Closed      bool
				Oldest      []string
				Newest      []string
			}
		}
		HTTP struct {
			Ready         string
			Headers       map[string]string
			ClosedStatus  int               `json:"closed_status"`
			ClosedDetail  string            `json:"closed_detail"`
			ClosedHeaders map[string]string `json:"closed_headers"`
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(playbackEventsFixtures))
	decoder.UseNumber()
	if err := decoder.Decode(&fixture); err != nil {
		t.Fatal(err)
	}
	steps, publications := 0, 0
	for _, test := range fixture.Cases {
		t.Run(test.Name, func(t *testing.T) {
			events := &playbackEvents{}
			subscriptions := map[string]*playbackSubscription{}
			for _, owner := range test.Owners {
				subscription, err := events.subscribe(owner)
				if err != nil {
					t.Fatal(err)
				}
				subscriptions[owner] = subscription
			}
			defer events.close()
			for index, step := range test.Steps {
				steps++
				for _, operation := range step.Operations {
					switch operation.Op {
					case "publish":
						publications++
						events.publish(operation.Owner, operation.View)
					case "fill":
						for i := 0; i < operation.Count; i++ {
							publications++
							view := make(map[string]any, len(operation.View))
							for key, value := range operation.View {
								view[key] = value
							}
							view["id"] = fmt.Sprintf("%s%d", operation.Prefix, i)
							events.publish(operation.Owner, view)
						}
					case "close":
						events.close()
					case "unsubscribe":
						events.unsubscribe(subscriptions[operation.Owner])
					default:
						t.Fatalf("unknown operation %s", operation.Op)
					}
				}
				for owner, subscription := range subscriptions {
					actual := []*string{}
					for len(subscription.pending) > 0 {
						message := <-subscription.pending
						if message == nil {
							actual = append(actual, nil)
						} else {
							data := message.data
							actual = append(actual, &data)
						}
					}
					if !reflect.DeepEqual(actual, step.Queues[owner]) {
						a, _ := json.Marshal(actual)
						b, _ := json.Marshal(step.Queues[owner])
						t.Fatalf("step %d owner %s queues differ: actual %s expected %s", index, owner, a, b)
					}
				}
				if len(events.views) != step.Views || len(events.subscribers) != step.Subscribers || events.closed != step.Closed || events.recent.Len() != len(events.views) {
					t.Fatalf("step %d cache/subscription/closed mismatch", index)
				}
				if step.Views > 0 {
					oldest := events.recent.Front().Value.(playbackEventView).key
					newest := events.recent.Back().Value.(playbackEventView).key
					if !reflect.DeepEqual([]string{oldest.owner, oldest.session}, step.Oldest) || !reflect.DeepEqual([]string{newest.owner, newest.session}, step.Newest) {
						t.Fatalf("step %d LRU order mismatch", index)
					}
				}
			}
			for _, subscription := range subscriptions {
				events.unsubscribe(subscription)
			}
		})
	}
	events := &playbackEvents{}
	auth := func(context.Context) (principal, error) { return principal{User: "owner"}, nil }
	response, reader, done := playbackEventHTTP(t, events, auth, time.Hour)
	if ready := playbackEventRead(t, reader); ready != fixture.HTTP.Ready {
		t.Fatalf("ready mismatch: %q", ready)
	}
	for key, value := range fixture.HTTP.Headers {
		if actual := response.Header.Get(key); actual != value {
			t.Fatalf("header %s: %q expected %q", key, actual, value)
		}
	}
	events.close()
	playbackEventFinished(t, done)
	recorder := httptest.NewRecorder()
	servePlaybackEvents(events, recorder, httptest.NewRequest("GET", "/api/playback/events", nil), auth, time.Hour)
	if recorder.Code != fixture.HTTP.ClosedStatus || !strings.Contains(recorder.Body.String(), fixture.HTTP.ClosedDetail) {
		t.Fatalf("closed response mismatch: %d %s", recorder.Code, recorder.Body)
	}
	for key, value := range fixture.HTTP.ClosedHeaders {
		if recorder.Header().Get(key) != value {
			t.Fatalf("closed header %s mismatch", key)
		}
	}
	t.Logf("actual Python cases=%d steps=%d publications=%d", len(fixture.Cases), steps, publications)
}

func playbackEventTestView(version int) map[string]any {
	return map[string]any{"id": "session", "version": version, "queue_version": int64(1), "transport_revision": json.Number("1"),
		"seek_revision": 1, "observed_state": "paused", "position": 0.0,
		"output": map[string]any{"id": "output", "generation": 1, "connected": true}}
}

func playbackEventHTTP(t *testing.T, events *playbackEvents, auth func(context.Context) (principal, error), heartbeat time.Duration) (*http.Response, *bufio.Reader, <-chan struct{}) {
	t.Helper()
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		servePlaybackEvents(events, w, r, auth, heartbeat)
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	request, err := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
	if err != nil {
		cancel()
		server.Close()
		t.Fatal(err)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		cancel()
		server.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		response.Body.Close()
		events.close()
		server.Close()
	})
	if response.StatusCode != 200 {
		t.Fatalf("unexpected SSE status %d", response.StatusCode)
	}
	return response, bufio.NewReader(response.Body), done
}

func playbackEventRead(t *testing.T, reader *bufio.Reader) string {
	t.Helper()
	var event strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE: %v", err)
		}
		event.WriteString(line)
		if line == "\n" {
			return event.String()
		}
	}
}

func playbackEventFinished(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE did not finish")
	}
}

func TestPlaybackEventsHTTPAuthBeforeClosed(t *testing.T) {
	events := &playbackEvents{}
	events.close()
	for _, header := range []string{"", "Basic forged", "Bearer synthetic-invalid"} {
		t.Run(header, func(t *testing.T) {
			request := httptest.NewRequest("GET", "/api/playback/events", nil)
			request.Header.Set("Authorization", header)
			calls := 0
			recorder := httptest.NewRecorder()
			servePlaybackEvents(events, recorder, request, func(context.Context) (principal, error) {
				calls++
				return principal{}, errUnauthorized
			}, time.Millisecond)
			if recorder.Code != 401 || calls != 1 || recorder.Header().Get("Retry-After") != "" {
				t.Fatalf("authentication was skipped: status=%d calls=%d", recorder.Code, calls)
			}
		})
	}
}

func TestPlaybackEventsHTTPRefreshAndRevocation(t *testing.T) {
	for _, mode := range []string{"token revoked", "grant revoked", "owner changed", "refresh failed"} {
		t.Run(mode, func(t *testing.T) {
			events := &playbackEvents{}
			var calls atomic.Int32
			var revoked atomic.Bool
			var rejected atomic.Bool
			auth := func(context.Context) (principal, error) {
				calls.Add(1)
				if revoked.Load() {
					rejected.Store(true)
					switch mode {
					case "owner changed":
						return principal{User: "other"}, nil
					case "refresh failed":
						return principal{}, errors.New("synthetic lookup failure")
					default:
						return principal{}, errUnauthorized
					}
				}
				return principal{User: "owner", Libraries: []string{"synthetic-library"}}, nil
			}
			_, reader, done := playbackEventHTTP(t, events, auth, 20*time.Millisecond)
			if event := playbackEventRead(t, reader); event != "event: ready\ndata: {}\n\n" {
				t.Fatalf("unexpected ready %q", event)
			}
			events.publish("other", playbackEventTestView(999))
			if event := playbackEventRead(t, reader); event != "event: heartbeat\ndata: {}\n\n" || calls.Load() < 2 {
				t.Fatalf("heartbeat/refresh mismatch %q calls=%d", event, calls.Load())
			}
			events.publish("owner", playbackEventTestView(2))
			for {
				event := playbackEventRead(t, reader)
				if event == "event: heartbeat\ndata: {}\n\n" {
					continue
				}
				if !strings.HasPrefix(event, "event: changed\n") || !strings.Contains(event, `"version":2`) {
					t.Fatalf("unexpected changed %q", event)
				}
				break
			}
			revoked.Store(true)
			playbackEventFinished(t, done)
			if remaining, err := io.ReadAll(reader); err != nil || strings.Contains(string(remaining), "event: changed") || !rejected.Load() {
				t.Fatalf("events after revocation: %q err=%v", remaining, err)
			}
			events.mu.Lock()
			defer events.mu.Unlock()
			if len(events.subscribers) != 0 {
				t.Fatal("revoked subscriber retained")
			}
		})
	}
}

func TestPlaybackEventsHTTPChangedGrantsRemainCurrent(t *testing.T) {
	events := &playbackEvents{}
	var phase atomic.Int32
	var refreshed atomic.Bool
	auth := func(context.Context) (principal, error) {
		libraries := []string{"old-library"}
		if phase.Load() > 0 {
			libraries = []string{"new-library"}
			refreshed.Store(true)
		}
		return principal{User: "owner", Libraries: libraries}, nil
	}
	_, reader, done := playbackEventHTTP(t, events, auth, 20*time.Millisecond)
	playbackEventRead(t, reader)
	phase.Store(1)
	for !refreshed.Load() {
		if event := playbackEventRead(t, reader); event != "event: heartbeat\ndata: {}\n\n" {
			t.Fatalf("unexpected grant refresh event %q", event)
		}
	}
	events.publish("owner", playbackEventTestView(2))
	for {
		event := playbackEventRead(t, reader)
		if strings.HasPrefix(event, "event: changed\n") {
			if !strings.Contains(event, `"version":2`) {
				t.Fatalf("unexpected event %q", event)
			}
			break
		}
		if event != "event: heartbeat\ndata: {}\n\n" {
			t.Fatalf("unexpected event %q", event)
		}
	}
	events.close()
	playbackEventFinished(t, done)
}

func TestPlaybackEventsHTTPRefreshUnderContinuousChanges(t *testing.T) {
	events := &playbackEvents{}
	var calls atomic.Int32
	auth := func(context.Context) (principal, error) {
		if calls.Add(1) >= 3 {
			return principal{}, errUnauthorized
		}
		return principal{User: "owner"}, nil
	}
	_, reader, done := playbackEventHTTP(t, events, auth, 20*time.Millisecond)
	playbackEventRead(t, reader)
	publishing := make(chan struct{})
	go func() {
		defer close(publishing)
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for version := 1; ; version++ {
			select {
			case <-done:
				return
			case <-ticker.C:
				events.publish("owner", playbackEventTestView(version))
			}
		}
	}()
	remaining, err := io.ReadAll(reader)
	if err != nil || !strings.Contains(string(remaining), "event: changed") {
		t.Fatalf("continuous event stream: %v", err)
	}
	playbackEventFinished(t, done)
	<-publishing
	if calls.Load() != 3 {
		t.Fatalf("refresh count=%d", calls.Load())
	}
}

func TestPlaybackEventsHTTPDisconnectAndClose(t *testing.T) {
	for _, reason := range []string{"disconnect", "close", "close while authenticating"} {
		t.Run(reason, func(t *testing.T) {
			events := &playbackEvents{}
			var calls atomic.Int32
			refreshing := make(chan struct{})
			auth := func(ctx context.Context) (principal, error) {
				if calls.Add(1) > 1 && reason == "close while authenticating" {
					close(refreshing)
					<-ctx.Done()
					return principal{}, ctx.Err()
				}
				return principal{User: "owner"}, nil
			}
			response, reader, done := playbackEventHTTP(t, events, auth, 20*time.Millisecond)
			playbackEventRead(t, reader)
			if reason == "disconnect" {
				response.Body.Close()
			} else {
				if reason == "close while authenticating" {
					select {
					case <-refreshing:
					case <-time.After(time.Second):
						t.Fatal("refresh did not start")
					}
				}
				events.close()
			}
			playbackEventFinished(t, done)
			events.mu.Lock()
			defer events.mu.Unlock()
			if len(events.subscribers) != 0 {
				t.Fatal("ended subscription retained")
			}
		})
	}
}

type playbackEventFailedWriter struct {
	header http.Header
	flush  bool
}

func (writer *playbackEventFailedWriter) Header() http.Header { return writer.header }
func (writer *playbackEventFailedWriter) WriteHeader(int)     {}
func (writer *playbackEventFailedWriter) Write(data []byte) (int, error) {
	if writer.flush {
		return len(data), nil
	}
	return 0, io.ErrClosedPipe
}
func (writer *playbackEventFailedWriter) FlushError() error { return io.ErrClosedPipe }

func TestPlaybackEventsFailedSendCleanup(t *testing.T) {
	for _, flush := range []bool{false, true} {
		events := &playbackEvents{}
		writer := &playbackEventFailedWriter{header: http.Header{}, flush: flush}
		servePlaybackEvents(events, writer, httptest.NewRequest("GET", "/", nil), func(context.Context) (principal, error) {
			return principal{User: "owner"}, nil
		}, time.Hour)
		if len(events.subscribers) != 0 {
			t.Fatal("failed send retained subscription")
		}
	}
}

func TestPlaybackEventsNativeTypesAndImmutableMessage(t *testing.T) {
	events := &playbackEvents{}
	subscription, _ := events.subscribe("owner")
	defer events.unsubscribe(subscription)
	view := playbackEventTestView(1)
	view["position"] = 2.5
	events.publish("owner", view)
	view["version"] = int64(999)
	view["output"].(map[string]any)["id"] = "mutated"
	message := <-subscription.pending
	if !strings.Contains(message.data, `"version":1`) || !strings.Contains(message.data, `"position":2`) || strings.Contains(message.data, "mutated") {
		t.Fatal("pending message borrowed mutable input")
	}
	for _, position := range []any{math.NaN(), math.Inf(1), math.Inf(-1), "0", nil, json.Number("invalid")} {
		view["position"] = position
		events.publish("owner", view)
		if len(subscription.pending) != 0 {
			t.Fatal("invalid position was published")
		}
	}
}

func TestPlaybackEventsConcurrentShutdown(t *testing.T) {
	for round := 0; round < 20; round++ {
		events := &playbackEvents{}
		pinned, _ := events.subscribe("owner")
		start := make(chan struct{})
		var workers sync.WaitGroup
		for worker := 0; worker < 8; worker++ {
			workers.Add(1)
			go func(worker int) {
				defer workers.Done()
				<-start
				for version := 0; version < 100; version++ {
					events.publish("owner", playbackEventTestView(worker*100+version))
					if subscription, err := events.subscribe("other"); err == nil {
						events.unsubscribe(subscription)
					}
				}
			}(worker)
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			events.close()
			events.close()
		}()
		close(start)
		workers.Wait()
		if message := <-pinned.pending; message != nil {
			t.Fatal("publication overwrote shutdown sentinel")
		}
		if subscription, err := events.subscribe("owner"); subscription != nil || !errors.Is(err, errPlaybackEventsClosed) {
			t.Fatal("closed service accepted subscriber")
		}
		events.unsubscribe(pinned)
		if len(events.subscribers) != 0 || len(events.views) > 1024 {
			t.Fatal("shutdown leaked state")
		}
	}
}
