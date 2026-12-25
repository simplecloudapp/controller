package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"controller-v2/internal/logger"
	"controller-v2/internal/models"
	"controller-v2/internal/wideevent"

	"go.uber.org/zap"
)

// ResponseCapture wraps http.ResponseWriter to capture the status code.
type ResponseCapture struct {
	http.ResponseWriter
	StatusCode int
	Written    bool
	event      *wideevent.WideEvent
}

// Unwrap exposes the underlying response writer so net/http.ResponseController
// can access optional interfaces (for example SetWriteDeadline).
func (rc *ResponseCapture) Unwrap() http.ResponseWriter {
	return rc.ResponseWriter
}

// NewResponseCapture creates a new ResponseCapture wrapping the given ResponseWriter.
func NewResponseCapture(w http.ResponseWriter, event ...*wideevent.WideEvent) *ResponseCapture {
	var evt *wideevent.WideEvent
	if len(event) > 0 {
		evt = event[0]
	}
	return &ResponseCapture{
		ResponseWriter: w,
		StatusCode:     http.StatusOK, // Default status code
		event:          evt,
	}
}

// WideEvent returns the request-wide event attached to this response writer.
func (rc *ResponseCapture) WideEvent() *wideevent.WideEvent {
	return rc.event
}

// WriteHeader captures the status code and calls the underlying WriteHeader.
func (rc *ResponseCapture) WriteHeader(statusCode int) {
	if !rc.Written {
		rc.StatusCode = statusCode
		rc.Written = true
	}
	rc.ResponseWriter.WriteHeader(statusCode)
}

// Write captures that we've written (implies 200 OK if WriteHeader wasn't called)
// and calls the underlying Write.
func (rc *ResponseCapture) Write(b []byte) (int, error) {
	if !rc.Written {
		rc.Written = true
	}
	return rc.ResponseWriter.Write(b)
}

// Hijack implements http.Hijacker for WebSocket support.
func (rc *ResponseCapture) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := rc.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("response writer does not support hijacking")
	}
	return hijacker.Hijack()
}

// Flush implements http.Flusher for streaming responses.
func (rc *ResponseCapture) Flush() {
	if flusher, ok := rc.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// RequestTimeoutMiddleware adds a deadline to the request context.
func RequestTimeoutMiddleware(timeout time.Duration, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if timeout <= 0 {
			next(w, r)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()

		next(w, r.WithContext(ctx))
	}
}

// RecoverMiddleware catches panics in handlers and responds with a JSON 500 error.
func RecoverMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			recovered := recover()
			if recovered == nil {
				return
			}

			requestID := wideevent.GetOrGenerateRequestID(r)
			logger.Error("Recovered panic in HTTP handler",
				zap.Any("panic", recovered),
				zap.String("method", r.Method),
				zap.String("path", r.URL.Path),
				zap.String("request_id", requestID),
				zap.ByteString("stack", debug.Stack()),
			)

			response := models.ErrorResponse{Error: "Internal server error"}
			data, err := json.Marshal(response)
			if err != nil {
				http.Error(w, "Internal server error", http.StatusInternalServerError)
				return
			}

			_ = writeJSONResponse(w, http.StatusInternalServerError, data)
		}()

		next(w, r)
	}
}

// WideEventMiddleware wraps an HTTP handler to create and emit wide events.
// It creates a WideEvent at the start of the request, attaches it to the context,
// and emits it after the handler completes.
func WideEventMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Create the wide event
		event := wideevent.NewHTTPEvent(r.Method, r.URL.Path)
		event.RequestID = wideevent.GetOrGenerateRequestID(r)
		event.Component = strings.TrimSpace(r.Header.Get(wideevent.ComponentHeader))

		// Set the request ID header in response for traceability
		w.Header().Set(wideevent.RequestIDHeader, event.RequestID)

		// Wrap the context with the event
		ctx := wideevent.WithEvent(r.Context(), event)
		r = r.WithContext(ctx)

		// Wrap the response writer to capture status code
		rc := NewResponseCapture(w, event)

		// Call the next handler
		next(rc, r)

		// Set outcome based on status code
		event.SetOutcomeFromStatus(rc.StatusCode)
		if rc.StatusCode >= http.StatusBadRequest && event.ErrorType == "" && event.ErrorMessage == "" {
			if rc.StatusCode >= http.StatusInternalServerError {
				event.SetError("http_server_error", http.StatusText(rc.StatusCode))
			} else {
				event.SetClientError(http.StatusText(rc.StatusCode))
			}
		}

		// Emit the event
		wideevent.Emit(event)
	}
}
