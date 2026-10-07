package main

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type playbackEventTransportWriter struct {
	http.ResponseWriter
	entered chan struct{}
	once    sync.Once
}

func (w *playbackEventTransportWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *playbackEventTransportWriter) Write(data []byte) (int, error) {
	if len(data) > 1<<20 {
		w.once.Do(func() { close(w.entered) })
	}
	return w.ResponseWriter.Write(data)
}

// Exercise the actual TCP write, not a mock that returns when ctx is canceled.
// The oversized internal fixture fills the socket while the client stops reads.
func TestPlaybackEventsTCPBackpressureShutdown(t *testing.T) {
	events := &playbackEvents{}
	entered, done := make(chan struct{}), make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		writer := &playbackEventTransportWriter{ResponseWriter: w, entered: entered}
		servePlaybackEvents(events, writer, r, func(context.Context) (principal, error) {
			return principal{User: "owner"}, nil
		}, time.Hour)
	}))
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err == nil {
			err = conn.(*net.TCPConn).SetReadBuffer(1024)
			if err != nil {
				conn.Close()
			}
		}
		return conn, err
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t.Cleanup(func() { events.close(); transport.CloseIdleConnections(); s.Close() })
	r, err := http.NewRequestWithContext(ctx, "GET", s.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := (&http.Client{Transport: transport}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if ready := playbackEventRead(t, bufio.NewReader(response.Body)); ready != "event: ready\ndata: {}\n\n" {
		t.Fatal("missing initial notification")
	}
	events.mu.Lock()
	for subscriber := range events.subscribers {
		playbackEventReplace(subscriber, &playbackEvent{data: strings.Repeat("x", 8<<20)})
	}
	events.mu.Unlock()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("fixture did not enter the large socket write")
	}
	select {
	case <-done:
		t.Fatal("client receive window did not block the response")
	case <-time.After(80 * time.Millisecond):
	}
	events.close()
	playbackEventFinished(t, done)
	events.mu.Lock()
	defer events.mu.Unlock()
	if len(events.subscribers) != 0 {
		t.Fatal("blocked TCP subscriber retained after shutdown")
	}
}

func TestPlaybackEventsTCPIdleBeyondWriteDeadline(t *testing.T) {
	events := &playbackEvents{}
	done := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		servePlaybackEvents(events, w, r, func(context.Context) (principal, error) {
			return principal{User: "owner"}, nil
		}, 16*time.Second)
	}))
	t.Cleanup(func() { events.close(); s.Close() })
	client := &http.Client{Timeout: 20 * time.Second}
	response, err := client.Get(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	playbackEventRead(t, reader)
	if event := playbackEventRead(t, reader); event != "event: heartbeat\ndata: {}\n\n" {
		t.Fatal("healthy idle stream lost its heartbeat")
	}
	events.publish("owner", playbackEventTestView(2))
	if event := playbackEventRead(t, reader); !strings.HasPrefix(event, "event: changed\n") {
		t.Fatal("healthy stream did not resume after idle")
	}
	events.close()
	playbackEventFinished(t, done)
}
