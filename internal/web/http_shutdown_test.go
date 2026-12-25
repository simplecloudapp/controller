package web

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestServeUntilCanceledReturnsAfterInFlightRequestFinishes(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var handlerFinished atomic.Bool
	server := &http.Server{Handler: http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		_, _ = io.WriteString(writer, "done")
		handlerFinished.Store(true)
	})}
	shutdownStarted := make(chan struct{})
	server.RegisterOnShutdown(func() { close(shutdownStarted) })
	listener := listenLocal(t)
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan bool, 1)
	go func() {
		err := serveUntilCanceled(ctx, server, listener, time.Minute)
		if err != nil {
			t.Errorf("serveUntilCanceled() = %v; want nil", err)
		}
		served <- handlerFinished.Load()
	}()
	responses := make(chan string, 1)
	go func() {
		body, err := getBody(listener.Addr())
		if err != nil {
			t.Errorf("in-flight request: %v", err)
		}
		responses <- body
	}()

	waitFor(t, entered, "request did not reach the handler")
	cancel()
	waitFor(t, shutdownStarted, "shutdown did not start after cancellation")
	if conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", listener.Addr().String()); err == nil {
		_ = conn.Close()
		t.Fatal("server accepted a new connection after shutdown started")
	}
	close(release)

	if finished := waitValue(t, served); !finished {
		t.Fatal("serveUntilCanceled returned before the in-flight request finished")
	}
	if body := waitValue(t, responses); body != "done" {
		t.Fatalf("in-flight response body = %q; want %q", body, "done")
	}
}

func TestServeUntilCanceledReportsRequestsStillRunningAtTimeout(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	server := &http.Server{Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-release
	})}
	listener := listenLocal(t)
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serveUntilCanceled(ctx, server, listener, time.Millisecond) }()
	requestFailed := make(chan error, 1)
	go func() {
		_, err := getBody(listener.Addr())
		requestFailed <- err
	}()

	waitFor(t, entered, "request did not reach the handler")
	cancel()

	if err := waitValue(t, served); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("serveUntilCanceled() = %v; want a deadline error", err)
	}
	if err := waitValue(t, requestFailed); err == nil {
		t.Fatal("request still running at the timeout got a response; want its connection closed")
	}
}

func TestServeUntilCanceledReturnsServeErrorWithoutCancellation(t *testing.T) {
	listener := listenLocal(t)
	_ = listener.Close()

	err := serveUntilCanceled(context.Background(), &http.Server{}, listener, time.Minute)

	if err == nil || errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("serveUntilCanceled() = %v; want the listener error", err)
	}
}

func TestEndOnShutdownEndsStreamsSoShutdownDoesNotWaitForThem(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	streaming := make(chan struct{})
	server := &http.Server{Handler: endOnShutdown(ctx, func(writer http.ResponseWriter, request *http.Request) {
		writer.(http.Flusher).Flush()
		close(streaming)
		<-request.Context().Done()
	})}
	listener := listenLocal(t)
	served := make(chan error, 1)
	go func() { served <- serveUntilCanceled(ctx, server, listener, time.Minute) }()
	go func() { _, _ = getBody(listener.Addr()) }()

	waitFor(t, streaming, "stream did not start")
	cancel()

	if err := waitValue(t, served); err != nil {
		t.Fatalf("serveUntilCanceled() = %v; want nil", err)
	}
}

func listenLocal(t *testing.T) net.Listener {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	return listener
}

func getBody(address net.Addr) (string, error) {
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+address.String(), nil)
	if err != nil {
		return "", err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", err
	}
	body, readErr := io.ReadAll(response.Body)
	return string(body), errors.Join(readErr, response.Body.Close())
}

func waitFor(t *testing.T, signal <-chan struct{}, failureMessage string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal(failureMessage)
	}
}

func waitValue[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a result")
	}
	var zero T
	return zero
}
