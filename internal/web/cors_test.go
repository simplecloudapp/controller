package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWithReadOnlyCORSHandlesGetPreflight(t *testing.T) {
	called := false
	handler := withReadOnlyCORS(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusTeapot)
	}))
	req := httptest.NewRequestWithContext(context.Background(), http.MethodOptions, "/v0/servers", nil)
	req.Header.Set("Origin", "https://dash.simplecloud.app")
	req.Header.Set("Access-Control-Request-Method", http.MethodGet)
	req.Header.Set("Access-Control-Request-Headers", "authorization,x-network-id,x-sc-component")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if called {
		t.Fatal("preflight must not reach the API handler")
	}
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d; want %d", rec.Code, http.StatusNoContent)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://dash.simplecloud.app" {
		t.Fatalf("Access-Control-Allow-Origin = %q; want dashboard origin", got)
	}
	assertHeaderContains(t, rec.Header().Get("Access-Control-Allow-Methods"), http.MethodGet)
	assertHeaderContains(t, rec.Header().Get("Access-Control-Allow-Methods"), http.MethodOptions)
	assertHeaderContains(t, rec.Header().Get("Access-Control-Allow-Headers"), "Authorization")
	assertHeaderContains(t, rec.Header().Get("Access-Control-Allow-Headers"), "Last-Event-ID")
	assertHeaderContains(t, rec.Header().Get("Access-Control-Allow-Headers"), "X-Network-ID")
	assertHeaderContains(t, rec.Header().Get("Access-Control-Allow-Headers"), "X-Network-Credential")
	assertHeaderContains(t, rec.Header().Get("Access-Control-Allow-Headers"), "X-Network-Secret")
	assertHeaderContains(t, rec.Header().Get("Access-Control-Allow-Headers"), "X-SC-Component")
	if got := rec.Header().Values("Vary"); len(got) == 0 {
		t.Fatal("expected Vary headers")
	}
}

func TestWithReadOnlyCORSAddsHeadersBeforeGetHandler(t *testing.T) {
	handler := withReadOnlyCORS(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/servers", nil)
	req.Header.Set("Origin", "https://dash.simplecloud.app")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d; want %d", rec.Code, http.StatusUnauthorized)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://dash.simplecloud.app" {
		t.Fatalf("Access-Control-Allow-Origin = %q; want dashboard origin", got)
	}
}

func TestWithReadOnlyCORSHandlesLogQueryPostPreflight(t *testing.T) {
	called := false
	handler := withReadOnlyCORS(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusTeapot)
	}))
	req := httptest.NewRequestWithContext(context.Background(), http.MethodOptions, "/v0/metrics/logs/query", nil)
	req.Header.Set("Origin", "https://dash.simplecloud.app")
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	req.Header.Set("Access-Control-Request-Headers", "content-type,x-network-id,x-network-credential")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if called {
		t.Fatal("log query preflight must not reach the API handler")
	}
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d; want %d", rec.Code, http.StatusNoContent)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://dash.simplecloud.app" {
		t.Fatalf("Access-Control-Allow-Origin = %q; want dashboard origin", got)
	}
	assertHeaderContains(t, rec.Header().Get("Access-Control-Allow-Methods"), http.MethodPost)
	assertHeaderContains(t, rec.Header().Get("Access-Control-Allow-Methods"), http.MethodOptions)
}

func TestWithReadOnlyCORSAddsHeadersBeforeLogQueryPostHandler(t *testing.T) {
	handler := withReadOnlyCORS(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v0/metrics/logs/query", strings.NewReader(`{}`))
	req.Header.Set("Origin", "https://dash.simplecloud.app")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d; want %d", rec.Code, http.StatusUnauthorized)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://dash.simplecloud.app" {
		t.Fatalf("Access-Control-Allow-Origin = %q; want dashboard origin", got)
	}
}

func TestWithReadOnlyCORSDoesNotEnableCrossOriginWrites(t *testing.T) {
	called := false
	handler := withReadOnlyCORS(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	req := httptest.NewRequestWithContext(context.Background(), http.MethodOptions, "/v0/server-groups", nil)
	req.Header.Set("Origin", "https://dash.simplecloud.app")
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if !called {
		t.Fatal("non-GET preflight should continue to normal routing")
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("Access-Control-Allow-Origin = %q; want empty", got)
	}
}

func TestWithReadOnlyCORSIgnoresNonAPIRoutes(t *testing.T) {
	handler := withReadOnlyCORS(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger/index.html", nil)
	req.Header.Set("Origin", "https://dash.simplecloud.app")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("Access-Control-Allow-Origin = %q; want empty", got)
	}
}

func assertHeaderContains(t *testing.T, headerValue, want string) {
	t.Helper()

	for _, value := range strings.Split(headerValue, ",") {
		if strings.EqualFold(strings.TrimSpace(value), want) {
			return
		}
	}
	t.Fatalf("header %q does not contain %q", headerValue, want)
}
