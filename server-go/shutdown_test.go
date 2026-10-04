package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
)

type closeObservedListener struct {
	net.Listener
	closed chan struct{}
	once   sync.Once
}

func (l *closeObservedListener) Close() error {
	err := l.Listener.Close()
	l.once.Do(func() { close(l.closed) })
	return err
}

func TestShutdownDrainsActiveHTTPResponse(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	observed := &closeObservedListener{Listener: listener, closed: make(chan struct{})}
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	httpServer := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		_, _ = io.WriteString(w, "complete response")
	})}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { finish(); cancel(); _ = httpServer.Close(); _ = listener.Close() })
	stopped := make(chan error, 1)
	go func() { stopped <- serveUntilShutdown(ctx, httpServer, observed) }()
	response := make(chan error, 1)
	client := &http.Client{Timeout: 3 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	go func() {
		r, err := client.Get("http://" + listener.Addr().String())
		if err == nil {
			defer r.Body.Close()
			var body []byte
			body, err = io.ReadAll(r.Body)
			if err == nil && (r.StatusCode != http.StatusOK || string(body) != "complete response") {
				err = errors.New("active response was not delivered completely")
			}
		}
		response <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not reach handler")
	}
	cancel()
	select {
	case <-observed.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not close listener")
	}
	select {
	case err := <-stopped:
		t.Fatalf("returned before active response drained: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	finish()
	select {
	case err := <-response:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("active response did not complete")
	}
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not finish after response drained")
	}
}

func TestServeFailureReturnsWithoutShutdownSignal(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = listener.Close()
	stopped := make(chan error, 1)
	go func() { stopped <- serveUntilShutdown(context.Background(), &http.Server{}, listener) }()
	select {
	case err := <-stopped:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("expected closed listener error, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("serve failure waited for a shutdown signal")
	}
}
