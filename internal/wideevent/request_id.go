package wideevent

import (
	"net/http"

	"github.com/google/uuid"
)

// RequestIDHeader is the standard header name for request IDs.
const RequestIDHeader = "X-Request-ID"

// ComponentHeader identifies the caller component to include in wide events.
const ComponentHeader = "X-SC-Component"

// GenerateRequestID creates a new unique request ID.
func GenerateRequestID() string {
	return uuid.New().String()
}

// GetOrGenerateRequestID extracts the request ID from the HTTP request header,
// or generates a new one if not present.
func GetOrGenerateRequestID(r *http.Request) string {
	if requestID := r.Header.Get(RequestIDHeader); requestID != "" {
		return requestID
	}
	return GenerateRequestID()
}
