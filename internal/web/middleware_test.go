package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"controller-v2/internal/models"
	"controller-v2/internal/wideevent"
)

type deadlineResponseWriter struct {
	header        http.Header
	writeDeadline time.Time
}

func (d *deadlineResponseWriter) Header() http.Header {
	if d.header == nil {
		d.header = make(http.Header)
	}
	return d.header
}

func (d *deadlineResponseWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

func (d *deadlineResponseWriter) WriteHeader(_ int) {}

func (d *deadlineResponseWriter) SetWriteDeadline(deadline time.Time) error {
	d.writeDeadline = deadline
	return nil
}

func TestResponseCapture_CapturesStatusCode(t *testing.T) {
	recorder := httptest.NewRecorder()
	rc := NewResponseCapture(recorder)

	rc.WriteHeader(http.StatusNotFound)

	if rc.StatusCode != http.StatusNotFound {
		t.Errorf("expected StatusCode %d, got %d", http.StatusNotFound, rc.StatusCode)
	}
	if !rc.Written {
		t.Error("expected Written to be true after WriteHeader")
	}
}

func TestResponseCapture_ResponseControllerSetWriteDeadline(t *testing.T) {
	base := &deadlineResponseWriter{}
	rc := NewResponseCapture(base)

	deadline := time.Unix(123, 0)
	if err := http.NewResponseController(rc).SetWriteDeadline(deadline); err != nil {
		t.Fatalf("expected SetWriteDeadline to succeed through ResponseCapture: %v", err)
	}

	if !base.writeDeadline.Equal(deadline) {
		t.Fatalf("expected write deadline %v, got %v", deadline, base.writeDeadline)
	}
}

func TestResponseCapture_WriteImpliesStatus200(t *testing.T) {
	recorder := httptest.NewRecorder()
	rc := NewResponseCapture(recorder)

	if _, err := rc.Write([]byte("hello")); err != nil {
		t.Fatalf("write response: %v", err)
	}

	if !rc.Written {
		t.Error("expected Written to be true after Write")
	}
	// StatusCode should still be default 200
	if rc.StatusCode != http.StatusOK {
		t.Errorf("expected StatusCode 200, got %d", rc.StatusCode)
	}
}

func TestResponseCapture_WriteHeaderOnlyOnce(t *testing.T) {
	recorder := httptest.NewRecorder()
	rc := NewResponseCapture(recorder)

	rc.WriteHeader(http.StatusCreated)
	rc.WriteHeader(http.StatusBadRequest) // Should be ignored

	if rc.StatusCode != http.StatusCreated {
		t.Errorf("expected StatusCode 201 (first call), got %d", rc.StatusCode)
	}
}

func TestWideEventMiddleware_CreatesEvent(t *testing.T) {
	var capturedEvent *wideevent.WideEvent

	handler := WideEventMiddleware(func(w http.ResponseWriter, r *http.Request) {
		capturedEvent = wideevent.FromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequestWithContext(context.Background(), "GET", "/v0/servers", nil)
	recorder := httptest.NewRecorder()

	handler(recorder, req)

	if capturedEvent == nil {
		t.Fatal("expected WideEvent in context")
	}
	if capturedEvent.Method != "GET" {
		t.Errorf("expected Method 'GET', got '%s'", capturedEvent.Method)
	}
	if capturedEvent.Path != "/v0/servers" {
		t.Errorf("expected Path '/v0/servers', got '%s'", capturedEvent.Path)
	}
}

func TestWideEventMiddleware_SetsRequestIDHeader(t *testing.T) {
	handler := WideEventMiddleware(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequestWithContext(context.Background(), "GET", "/test", nil)
	recorder := httptest.NewRecorder()

	handler(recorder, req)

	requestID := recorder.Header().Get(wideevent.RequestIDHeader)
	if requestID == "" {
		t.Error("expected X-Request-ID header to be set")
	}
}

func TestWideEventMiddleware_UsesProvidedRequestID(t *testing.T) {
	handler := WideEventMiddleware(func(w http.ResponseWriter, r *http.Request) {
		event := wideevent.FromContext(r.Context())
		if event.RequestID != "custom-request-id" {
			t.Errorf("expected RequestID 'custom-request-id', got '%s'", event.RequestID)
		}
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequestWithContext(context.Background(), "GET", "/test", nil)
	req.Header.Set(wideevent.RequestIDHeader, "custom-request-id")
	recorder := httptest.NewRecorder()

	handler(recorder, req)
}

func TestWideEventMiddleware_AttachesComponentHeader(t *testing.T) {
	handler := WideEventMiddleware(func(w http.ResponseWriter, r *http.Request) {
		event := wideevent.FromContext(r.Context())
		if event.Component != "serverhost" {
			t.Errorf("expected Component 'serverhost', got '%s'", event.Component)
		}
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequestWithContext(context.Background(), "GET", "/test", nil)
	req.Header.Set(wideevent.ComponentHeader, " serverhost ")
	recorder := httptest.NewRecorder()

	handler(recorder, req)
}

func TestRecoverMiddleware_RecoversPanic(t *testing.T) {
	handler := RecoverMiddleware(func(_ http.ResponseWriter, _ *http.Request) {
		panic("boom")
	})

	req := httptest.NewRequestWithContext(context.Background(), "GET", "/panic", nil)
	recorder := httptest.NewRecorder()

	handler(recorder, req)

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("expected status %d, got %d", http.StatusInternalServerError, recorder.Code)
	}

	var response models.ErrorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("expected JSON error response: %v", err)
	}
	if response.Error != "Internal server error" {
		t.Fatalf("unexpected error message: %q", response.Error)
	}
}

func TestRequestTimeoutMiddleware_SetsContextDeadline(t *testing.T) {
	timeout := 100 * time.Millisecond

	handler := RequestTimeoutMiddleware(timeout, func(w http.ResponseWriter, r *http.Request) {
		deadline, ok := r.Context().Deadline()
		if !ok {
			t.Fatal("expected request context to have deadline")
		}

		remaining := time.Until(deadline)
		if remaining <= 0 || remaining > timeout+20*time.Millisecond {
			t.Fatalf("unexpected deadline remaining: %s", remaining)
		}

		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequestWithContext(context.Background(), "GET", "/timeout", nil)
	recorder := httptest.NewRecorder()
	handler(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, recorder.Code)
	}
}
