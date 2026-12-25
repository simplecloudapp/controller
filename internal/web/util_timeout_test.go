package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"controller-v2/internal/models"
	"controller-v2/internal/wideevent"
)

func decodeErrorResponse(t *testing.T, recorder *httptest.ResponseRecorder) models.ErrorResponse {
	t.Helper()

	var response models.ErrorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("expected JSON error response: %v", err)
	}
	return response
}

func TestRespondWithServiceError_TimeoutFromError(t *testing.T) {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	recorder := httptest.NewRecorder()

	respondWithServiceError(recorder, req, context.DeadlineExceeded, "Failed to query logs")

	if recorder.Code != http.StatusGatewayTimeout {
		t.Fatalf("expected status %d, got %d", http.StatusGatewayTimeout, recorder.Code)
	}
	response := decodeErrorResponse(t, recorder)
	if response.Error != "Request timed out" {
		t.Fatalf("expected timeout error message, got %q", response.Error)
	}
}

func TestRespondWithServiceError_TimeoutFromContext(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/test", nil)
	recorder := httptest.NewRecorder()

	respondWithServiceError(recorder, req, errors.New("query canceled"), "Failed to query logs")

	if recorder.Code != http.StatusGatewayTimeout {
		t.Fatalf("expected status %d, got %d", http.StatusGatewayTimeout, recorder.Code)
	}
	response := decodeErrorResponse(t, recorder)
	if response.Error != "Request timed out" {
		t.Fatalf("expected timeout error message, got %q", response.Error)
	}
}

func TestRespondWithServiceError_InternalError(t *testing.T) {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	recorder := httptest.NewRecorder()

	respondWithServiceError(recorder, req, errors.New("db unavailable"), "Failed to query logs")

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("expected status %d, got %d", http.StatusInternalServerError, recorder.Code)
	}
	response := decodeErrorResponse(t, recorder)
	if response.Error != "Failed to query logs" {
		t.Fatalf("expected internal error message, got %q", response.Error)
	}
}

func TestRespondWithInternalError_SetsWideEventCause(t *testing.T) {
	reqErr := errors.New("db unavailable")
	event := wideevent.NewHTTPEvent(http.MethodGet, "/test")
	recorder := httptest.NewRecorder()
	rc := NewResponseCapture(recorder, event)

	respondWithInternalError(rc, reqErr, "Failed to query logs")

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("expected status %d, got %d", http.StatusInternalServerError, recorder.Code)
	}
	response := decodeErrorResponse(t, recorder)
	if response.Error != "Failed to query logs" {
		t.Fatalf("expected internal error message, got %q", response.Error)
	}
	if event.ErrorType != wideEventErrorTypeInternal {
		t.Fatalf("expected error type %q, got %q", wideEventErrorTypeInternal, event.ErrorType)
	}
	if event.ErrorMessage != "db unavailable" {
		t.Fatalf("expected error message %q, got %q", "db unavailable", event.ErrorMessage)
	}
}

func TestRespondWithErrorSetsDefaultWideEventError(t *testing.T) {
	tests := []struct {
		name            string
		status          int
		wantErrorType   string
		wantErrorOutput string
	}{
		{
			name:            "client error",
			status:          http.StatusBadRequest,
			wantErrorType:   "client_error",
			wantErrorOutput: "invalid request",
		},
		{
			name:            "server error",
			status:          http.StatusInternalServerError,
			wantErrorType:   "http_server_error",
			wantErrorOutput: "invalid request",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event := wideevent.NewHTTPEvent(http.MethodGet, "/test")
			recorder := httptest.NewRecorder()
			capture := NewResponseCapture(recorder, event)

			respondWithError(capture, tt.status, "invalid request")

			if event.ErrorType != tt.wantErrorType {
				t.Fatalf("error type = %q; want %q", event.ErrorType, tt.wantErrorType)
			}
			if event.ErrorMessage != tt.wantErrorOutput {
				t.Fatalf("error message = %q; want %q", event.ErrorMessage, tt.wantErrorOutput)
			}
		})
	}
}

func TestRespondWithServiceError_Timeout_SetsWideEventCause(t *testing.T) {
	event := wideevent.NewHTTPEvent(http.MethodGet, "/test")
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	recorder := httptest.NewRecorder()
	rc := NewResponseCapture(recorder, event)

	respondWithServiceError(rc, req, context.DeadlineExceeded, "Failed to query logs")

	if event.ErrorType != wideEventErrorTypeTimeout {
		t.Fatalf("expected error type %q, got %q", wideEventErrorTypeTimeout, event.ErrorType)
	}
	if event.ErrorMessage != context.DeadlineExceeded.Error() {
		t.Fatalf("expected error message %q, got %q", context.DeadlineExceeded.Error(), event.ErrorMessage)
	}
}

func TestRespondWithServiceError_Internal_SetsWideEventCause(t *testing.T) {
	reqErr := errors.New("query canceled")
	event := wideevent.NewHTTPEvent(http.MethodGet, "/test")
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	recorder := httptest.NewRecorder()
	rc := NewResponseCapture(recorder, event)

	respondWithServiceError(rc, req, reqErr, "Failed to query logs")

	if event.ErrorType != wideEventErrorTypeService {
		t.Fatalf("expected error type %q, got %q", wideEventErrorTypeService, event.ErrorType)
	}
	if event.ErrorMessage != reqErr.Error() {
		t.Fatalf("expected error message %q, got %q", reqErr.Error(), event.ErrorMessage)
	}
}
