package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

const (
	testUUID1 = "550e8400-e29b-41d4-a716-446655440000"
	testUUID2 = "123e4567-e89b-12d3-a456-426614174000"
)

func TestGetRequiredUUIDParam(t *testing.T) {
	t.Run("missing query param", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test", nil)
		rec := httptest.NewRecorder()

		_, ok := getRequiredUUIDParam(rec, req, "server_group_id")
		if ok {
			t.Fatal("expected parsing to fail for missing param")
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
		}
		response := decodeErrorResponse(t, rec)
		if response.Error != "Server Group ID is required" {
			t.Fatalf("unexpected error message: %q", response.Error)
		}
	})

	t.Run("invalid uuid", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?server_group_id=not-a-uuid", nil)
		rec := httptest.NewRecorder()

		_, ok := getRequiredUUIDParam(rec, req, "server_group_id")
		if ok {
			t.Fatal("expected parsing to fail for invalid uuid")
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
		}
		response := decodeErrorResponse(t, rec)
		if response.Error != "Invalid Server Group ID format" {
			t.Fatalf("unexpected error message: %q", response.Error)
		}
	})

	t.Run("valid uuid", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?server_group_id="+testUUID1, nil)
		rec := httptest.NewRecorder()

		got, ok := getRequiredUUIDParam(rec, req, "server_group_id")
		if !ok {
			t.Fatal("expected parsing to succeed")
		}
		if !got.Valid {
			t.Fatal("expected parsed uuid to be valid")
		}
		if got.String() != testUUID1 {
			t.Fatalf("expected uuid %q, got %q", testUUID1, got.String())
		}
		if rec.Body.Len() != 0 || len(rec.Header()) != 0 {
			t.Fatalf("successful parsing wrote a response: headers=%v body=%q", rec.Header(), rec.Body.String())
		}
	})
}

func TestGetOptionalUUIDParam(t *testing.T) {
	t.Run("missing returns zero uuid and no error", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test", nil)
		rec := httptest.NewRecorder()

		got, ok := getOptionalUUIDParam(rec, req, "serverhost_id")
		if !ok {
			t.Fatal("expected optional parsing to succeed when missing")
		}
		if got.Valid {
			t.Fatal("expected missing optional uuid to be invalid/zero")
		}
		if rec.Body.Len() != 0 || len(rec.Header()) != 0 {
			t.Fatalf("successful parsing wrote a response: headers=%v body=%q", rec.Header(), rec.Body.String())
		}
	})

	t.Run("invalid uuid returns bad request", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?serverhost_id=bad", nil)
		rec := httptest.NewRecorder()

		_, ok := getOptionalUUIDParam(rec, req, "serverhost_id")
		if ok {
			t.Fatal("expected optional parsing to fail for invalid uuid")
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
		}
		response := decodeErrorResponse(t, rec)
		if response.Error != "Invalid Serverhost ID format" {
			t.Fatalf("unexpected error message: %q", response.Error)
		}
	})
}

func TestQueryParamLabel(t *testing.T) {
	tests := []struct {
		paramName string
		expected  string
	}{
		{"server_group_id", "Server Group ID"},
		{"player_id", "Player ID"},
		{"", "ID"},
	}

	for _, tt := range tests {
		if got := queryParamLabel(tt.paramName); got != tt.expected {
			t.Fatalf("queryParamLabel(%q) = %q, want %q", tt.paramName, got, tt.expected)
		}
	}
}
