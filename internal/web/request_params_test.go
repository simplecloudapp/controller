package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestGetRequiredQueryParam(t *testing.T) {
	t.Run("missing param", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test", nil)
		rec := httptest.NewRecorder()

		_, ok := getRequiredQueryParam(rec, req, "player_id")
		if ok {
			t.Fatal("expected parsing to fail")
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
		}
		response := decodeErrorResponse(t, rec)
		if response.Error != "player_id is required" {
			t.Fatalf("unexpected error message: %q", response.Error)
		}
	})

	t.Run("trimmed value", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?player_id=+abc123+", nil)
		rec := httptest.NewRecorder()

		value, ok := getRequiredQueryParam(rec, req, "player_id")
		if !ok {
			t.Fatal("expected parsing to succeed")
		}
		if value != "abc123" {
			t.Fatalf("expected trimmed value, got %q", value)
		}
		if rec.Body.Len() != 0 || len(rec.Header()) != 0 {
			t.Fatalf("successful parsing wrote a response: headers=%v body=%q", rec.Header(), rec.Body.String())
		}
	})
}

func TestGetCSVQueryParam(t *testing.T) {
	t.Run("missing value returns nil", func(t *testing.T) {
		values := url.Values{}
		result := getCSVQueryParam(values, "state")
		if result != nil {
			t.Fatalf("expected nil result, got %#v", result)
		}
	})

	t.Run("splits and trims values", func(t *testing.T) {
		values := url.Values{
			"state": {" RUNNING, ,STARTING,STOPPED "},
		}
		result := getCSVQueryParam(values, "state")
		if len(result) != 3 {
			t.Fatalf("expected 3 values, got %d", len(result))
		}
		if result[0] != "RUNNING" || result[1] != "STARTING" || result[2] != "STOPPED" {
			t.Fatalf("unexpected result: %#v", result)
		}
	})
}

func TestGetRequiredValidatedQueryParam(t *testing.T) {
	isUUID := IsValidUUID

	t.Run("missing param", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test", nil)
		rec := httptest.NewRecorder()

		_, ok := getRequiredValidatedQueryParam(rec, req, "player_id", isUUID, "player_id must be a valid UUID")
		if ok {
			t.Fatal("expected parsing to fail")
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
		}
		response := decodeErrorResponse(t, rec)
		if response.Error != "player_id is required" {
			t.Fatalf("unexpected error message: %q", response.Error)
		}
	})

	t.Run("invalid value", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?player_id=bad", nil)
		rec := httptest.NewRecorder()

		_, ok := getRequiredValidatedQueryParam(rec, req, "player_id", isUUID, "player_id must be a valid UUID")
		if ok {
			t.Fatal("expected parsing to fail")
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
		}
		response := decodeErrorResponse(t, rec)
		if response.Error != "player_id must be a valid UUID" {
			t.Fatalf("unexpected error message: %q", response.Error)
		}
	})

	t.Run("invalid value with default message", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?player_id=bad", nil)
		rec := httptest.NewRecorder()

		_, ok := getRequiredValidatedQueryParam(rec, req, "player_id", isUUID, "")
		if ok {
			t.Fatal("expected parsing to fail")
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
		}
		response := decodeErrorResponse(t, rec)
		if response.Error != "player_id is invalid" {
			t.Fatalf("unexpected error message: %q", response.Error)
		}
	})

	t.Run("valid value", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?player_id="+testUUID1, nil)
		rec := httptest.NewRecorder()

		value, ok := getRequiredValidatedQueryParam(rec, req, "player_id", isUUID, "player_id must be a valid UUID")
		if !ok {
			t.Fatal("expected parsing to succeed")
		}
		if value != testUUID1 {
			t.Fatalf("expected %q, got %q", testUUID1, value)
		}
		if rec.Body.Len() != 0 || len(rec.Header()) != 0 {
			t.Fatalf("successful parsing wrote a response: headers=%v body=%q", rec.Header(), rec.Body.String())
		}
	})
}

func TestParsePaginationClamp(t *testing.T) {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?limit=0&offset=2", nil)
	rec := httptest.NewRecorder()

	limit, offset, ok := parsePagination(rec, req, paginationConfig{
		DefaultLimit: 50,
		MaxLimit:     100,
		Mode:         paginationParseClamp,
	})
	if !ok {
		t.Fatal("expected parsing to succeed")
	}
	if limit != 50 {
		t.Fatalf("expected default limit 50, got %d", limit)
	}
	if offset != 2 {
		t.Fatalf("expected offset 2, got %d", offset)
	}
	if rec.Body.Len() != 0 || len(rec.Header()) != 0 {
		t.Fatalf("successful parsing wrote a response: headers=%v body=%q", rec.Header(), rec.Body.String())
	}
}

func TestParsePaginationStrict(t *testing.T) {
	t.Run("invalid limit", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?limit=0", nil)
		rec := httptest.NewRecorder()

		_, _, ok := parsePagination(rec, req, paginationConfig{
			DefaultLimit: 50,
			MaxLimit:     100,
			Mode:         paginationParseStrict,
		})
		if ok {
			t.Fatal("expected parsing to fail")
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
		}
		response := decodeErrorResponse(t, rec)
		if response.Error != "limit must be at least 1" {
			t.Fatalf("unexpected message: %q", response.Error)
		}
	})

	t.Run("invalid negative offset", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?offset=-1", nil)
		rec := httptest.NewRecorder()

		_, _, ok := parsePagination(rec, req, paginationConfig{
			DefaultLimit: 50,
			MaxLimit:     100,
			Mode:         paginationParseStrict,
		})
		if ok {
			t.Fatal("expected parsing to fail")
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
		}
		response := decodeErrorResponse(t, rec)
		if response.Error != "offset must be non-negative" {
			t.Fatalf("unexpected message: %q", response.Error)
		}
	})

	t.Run("clamp large limit", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v0/test?limit=1000", nil)
		rec := httptest.NewRecorder()

		limit, _, ok := parsePagination(rec, req, paginationConfig{
			DefaultLimit: 50,
			MaxLimit:     100,
			Mode:         paginationParseStrict,
		})
		if !ok {
			t.Fatal("expected parsing to succeed")
		}
		if limit != 100 {
			t.Fatalf("expected clamped limit 100, got %d", limit)
		}
		if rec.Body.Len() != 0 || len(rec.Header()) != 0 {
			t.Fatalf("successful parsing wrote a response: headers=%v body=%q", rec.Header(), rec.Body.String())
		}
	})
}

func TestParsePaginationPreservesValidationPrecedence(t *testing.T) {
	req := httptest.NewRequestWithContext(
		context.Background(),
		http.MethodGet,
		"/v0/test?limit=not-a-number&offset=-1",
		nil,
	)
	rec := httptest.NewRecorder()

	_, _, ok := parsePagination(rec, req, paginationConfig{
		DefaultLimit: 50,
		MaxLimit:     100,
		Mode:         paginationParseStrict,
	})
	if ok {
		t.Fatal("expected parsing to fail")
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
	}
	response := decodeErrorResponse(t, rec)
	if response.Error != "limit must be an integer" {
		t.Fatalf("unexpected message: %q", response.Error)
	}
}

func TestParseUUIDStringList(t *testing.T) {
	ids, err := parseUUIDStringList([]string{testUUID1, testUUID2})
	if err != nil {
		t.Fatalf("expected parse to succeed, got %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("expected 2 ids, got %d", len(ids))
	}

	_, err = parseUUIDStringList([]string{testUUID1, "invalid"})
	if err == nil {
		t.Fatal("expected parse to fail for invalid uuid")
	}
}
