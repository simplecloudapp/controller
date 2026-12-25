package registry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestClientGetLatestVersionHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
				return nil, request.Context().Err()
			}),
		},
		cache: make(map[string]cachedVersion),
	}

	_, err := client.GetLatestVersion(ctx, "serverhost")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("GetLatestVersion() error = %v, want context canceled", err)
	}
}

type closeErrorReadCloser struct {
	io.Reader
	err        error
	closeCalls int
}

func (r *closeErrorReadCloser) Close() error {
	r.closeCalls++
	return r.err
}

func TestClientGetLatestVersionCachesVersionWhenResponseBodyCloseFails(t *testing.T) {
	closeErr := errors.New("close registry body")
	requestCount := 0
	responseBody := &closeErrorReadCloser{
		Reader: strings.NewReader(`[{"version":"2.1.0"}]`),
		err:    closeErr,
	}
	var registryRequest *http.Request
	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
				requestCount++
				registryRequest = request
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       responseBody,
					Header:     make(http.Header),
				}, nil
			}),
		},
		cache: make(map[string]cachedVersion),
	}

	version, err := client.GetLatestVersion(context.Background(), "serverhost")
	if err != nil {
		t.Fatalf("GetLatestVersion() error = %v, want nil", err)
	}
	if version != "2.1.0" {
		t.Fatalf("GetLatestVersion() version = %q, want 2.1.0", version)
	}
	if registryRequest.Method != http.MethodGet {
		t.Fatalf("request method = %s, want GET", registryRequest.Method)
	}
	if registryRequest.URL.String() != RegistryURL+"/v1/applications/serverhost/releases" {
		t.Fatalf("request URL = %s", registryRequest.URL)
	}

	cachedVersion, err := client.GetLatestVersion(context.Background(), "serverhost")
	if err != nil {
		t.Fatalf("cached GetLatestVersion() error = %v, want nil", err)
	}
	if cachedVersion != "2.1.0" {
		t.Fatalf("cached GetLatestVersion() version = %q, want 2.1.0", cachedVersion)
	}
	if requestCount != 1 {
		t.Fatalf("registry request count = %d, want 1", requestCount)
	}
	if responseBody.closeCalls != 1 {
		t.Fatalf("response body close calls = %d, want 1", responseBody.closeCalls)
	}
}

func TestClientGetLatestVersionFirstCallerCancellationDoesNotCancelSharedFetch(t *testing.T) {
	requestStarted := make(chan struct{})
	releaseResponse := make(chan struct{})
	var requestCount atomic.Int32
	client := newBlockingTestClient(requestStarted, releaseResponse, &requestCount)

	firstCtx, cancelFirst := context.WithCancel(context.Background())
	firstResult := getLatestVersionAsync(firstCtx, client)
	<-requestStarted

	healthyCtx := newDoneObservedContext(context.Background())
	healthyResult := getLatestVersionAsync(healthyCtx, client)
	assertDoneObserved(t, healthyCtx)

	cancelFirst()
	assertVersionResult(t, firstResult, "", context.Canceled)

	close(releaseResponse)
	assertVersionResult(t, healthyResult, "2.1.0", nil)
	if got := requestCount.Load(); got != 1 {
		t.Fatalf("registry request count = %d, want 1", got)
	}
}

func TestClientGetLatestVersionCanceledWaiterReturnsWhileSharedFetchContinues(t *testing.T) {
	requestStarted := make(chan struct{})
	releaseResponse := make(chan struct{})
	var requestCount atomic.Int32
	client := newBlockingTestClient(requestStarted, releaseResponse, &requestCount)

	healthyResult := getLatestVersionAsync(context.Background(), client)
	<-requestStarted

	waiterCtx, cancelWaiter := context.WithCancel(context.Background())
	observedWaiterCtx := newDoneObservedContext(waiterCtx)
	waiterResult := getLatestVersionAsync(observedWaiterCtx, client)
	assertDoneObserved(t, observedWaiterCtx)

	cancelWaiter()
	assertVersionResult(t, waiterResult, "", context.Canceled)
	assertStillWaiting(t, healthyResult)

	close(releaseResponse)
	assertVersionResult(t, healthyResult, "2.1.0", nil)
	if got := requestCount.Load(); got != 1 {
		t.Fatalf("registry request count = %d, want 1", got)
	}
}

func TestClientGetLatestVersionSharedFetchIsBounded(t *testing.T) {
	const fetchTimeout = 50 * time.Millisecond

	requestStarted := make(chan struct{})
	requestDone := make(chan error, 1)
	client := &Client{
		httpClient: &http.Client{
			Timeout: fetchTimeout,
			Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
				close(requestStarted)
				<-request.Context().Done()
				requestDone <- request.Context().Err()
				return nil, request.Context().Err()
			}),
		},
		cache: make(map[string]cachedVersion),
	}

	result := getLatestVersionAsync(context.Background(), client)
	<-requestStarted

	select {
	case err := <-requestDone:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("request context error = %v, want deadline exceeded", err)
		}
	case <-time.After(time.Second):
		t.Fatal("shared registry fetch did not reach its deadline")
	}
	assertVersionResult(t, result, "", context.DeadlineExceeded)
}

type versionResult struct {
	version string
	err     error
}

type doneObservedContext struct {
	deadline   func() (time.Time, bool)
	done       <-chan struct{}
	err        func() error
	value      func(any) any
	doneCalled chan struct{}
	once       sync.Once
}

func newDoneObservedContext(ctx context.Context) *doneObservedContext {
	return &doneObservedContext{
		deadline:   ctx.Deadline,
		done:       ctx.Done(),
		err:        ctx.Err,
		value:      ctx.Value,
		doneCalled: make(chan struct{}),
	}
}

func (c *doneObservedContext) Deadline() (time.Time, bool) {
	return c.deadline()
}

func (c *doneObservedContext) Done() <-chan struct{} {
	c.once.Do(func() {
		close(c.doneCalled)
	})
	return c.done
}

func (c *doneObservedContext) Err() error {
	return c.err()
}

func (c *doneObservedContext) Value(key any) any {
	return c.value(key)
}

func getLatestVersionAsync(ctx context.Context, client *Client) <-chan versionResult {
	result := make(chan versionResult, 1)
	go func() {
		version, err := client.GetLatestVersion(ctx, "serverhost")
		result <- versionResult{version: version, err: err}
	}()
	return result
}

func newBlockingTestClient(
	requestStarted chan<- struct{},
	releaseResponse <-chan struct{},
	requestCount *atomic.Int32,
) *Client {
	return &Client{
		httpClient: &http.Client{
			Timeout: time.Second,
			Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
				if requestCount.Add(1) == 1 {
					close(requestStarted)
				}
				select {
				case <-releaseResponse:
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`[{"version":"2.1.0"}]`)),
						Header:     make(http.Header),
					}, nil
				case <-request.Context().Done():
					return nil, request.Context().Err()
				}
			}),
		},
		cache: make(map[string]cachedVersion),
	}
}

func assertStillWaiting(t *testing.T, result <-chan versionResult) {
	t.Helper()
	select {
	case got := <-result:
		t.Fatalf("GetLatestVersion() returned early: version = %q, error = %v", got.version, got.err)
	case <-time.After(25 * time.Millisecond):
	}
}

func assertDoneObserved(t *testing.T, ctx *doneObservedContext) {
	t.Helper()
	select {
	case <-ctx.doneCalled:
	case <-time.After(time.Second):
		t.Fatal("GetLatestVersion() did not begin waiting for its result")
	}
}

func assertVersionResult(
	t *testing.T,
	result <-chan versionResult,
	wantVersion string,
	wantErr error,
) {
	t.Helper()
	select {
	case got := <-result:
		if got.version != wantVersion {
			t.Fatalf("GetLatestVersion() version = %q, want %q", got.version, wantVersion)
		}
		if !errors.Is(got.err, wantErr) {
			t.Fatalf("GetLatestVersion() error = %v, want %v", got.err, wantErr)
		}
	case <-time.After(time.Second):
		t.Fatal("GetLatestVersion() did not return")
	}
}
