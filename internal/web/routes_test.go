package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestRegisterPlainRoutes(t *testing.T) {
	mux := http.NewServeMux()
	wrapped := false

	routes := []plainRoute{
		{pattern: "GET /v0/test", handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }},
	}

	registerPlainRoutes(mux, routes, func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			wrapped = true
			next(w, r)
		}
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if !wrapped {
		t.Fatal("expected wrapper to be applied")
	}
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
	}
}

func TestRegisterScopedRoutes(t *testing.T) {
	mux := http.NewServeMux()
	wrapped := false

	routes := []scopedRoute{
		{pattern: "GET /v0/test", handler: func(_ *HTTPNetworkScopedRequest, w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusAccepted)
		}},
	}

	registerScopedRoutes(mux, routes, func(route scopedRoute) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			wrapped = true
			route.handler(&HTTPNetworkScopedRequest{}, w, r)
		}
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if !wrapped {
		t.Fatal("expected scoped wrapper to be applied")
	}
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected status %d, got %d", http.StatusAccepted, rec.Code)
	}
}

// TestRouteTableFullIdentityContract also catches a change to these routes,
// but a change that also updates its expected table passes it. This test
// keeps the plaintext secret ban even then.
func TestRouteTableHasEncryptedSecretWritesAndNoPlaintextSecretPost(t *testing.T) {
	seen := make(map[string]struct{})
	for _, entry := range loadRouteInventory(t) {
		seen[entry.method+" "+entry.path] = struct{}{}
	}
	if _, exists := seen["POST /v0/secrets"]; exists {
		t.Fatal("plaintext secret publishing route must not be registered")
	}
	for _, pattern := range []string{"POST /v0/secrets/encrypted", "PUT /v0/secrets/encrypted"} {
		if _, exists := seen[pattern]; !exists {
			t.Fatalf("encrypted secret write route %q must be registered", pattern)
		}
	}
}

func TestRouteTableFullIdentityContract(t *testing.T) {
	assertRouteContract(t, expectedRouteContract, loadRouteInventory(t))
}

// The pre-rename /v0/networks/secrets routes stay registered as aliases until
// every client has moved to /v0/networks/passwords. Comparing the registered
// handlers proves the alias serves the same code, not merely that the pattern
// appears in the route table.
func TestDeprecatedNetworkSecretRoutesAliasPasswordHandlers(t *testing.T) {
	routes := (&HTTPServer{}).plainRoutes()

	handlers := make(map[string]uintptr, len(routes))
	for _, route := range routes {
		handlers[route.pattern] = reflect.ValueOf(route.handler).Pointer()
	}

	for _, method := range []string{"GET", "POST", "DELETE"} {
		current, ok := handlers[method+" /v0/networks/passwords"]
		if !ok {
			t.Fatalf("expected %s /v0/networks/passwords to be registered", method)
		}
		deprecated, ok := handlers[method+" /v0/networks/secrets"]
		if !ok {
			t.Fatalf("expected deprecated %s /v0/networks/secrets alias to remain registered", method)
		}
		if current != deprecated {
			t.Fatalf("%s /v0/networks/secrets must be served by the same handler as /v0/networks/passwords", method)
		}
	}
}

func TestRequiredUUIDQueryResourceID(t *testing.T) {
	resolver := requiredUUIDQueryResourceID("server_group_id")

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?server_group_id="+testUUID1, nil)
	resourceID, ok := resolver(req)
	if !ok {
		t.Fatal("expected resolver to succeed for valid uuid")
	}
	if resourceID != testUUID1 {
		t.Fatalf("expected resource id %q, got %q", testUUID1, resourceID)
	}

	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?server_group_id=bad", nil)
	if _, ok := resolver(req); ok {
		t.Fatal("expected resolver to fail for invalid uuid")
	}

	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test", nil)
	if _, ok := resolver(req); ok {
		t.Fatal("expected resolver to fail for missing uuid")
	}
}
