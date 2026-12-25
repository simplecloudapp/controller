package web

import (
	"controller-v2/internal/logger"
	"embed"
	"net/http"

	"go.uber.org/zap"
)

//go:embed docs/swagger.json
var swaggerJSON embed.FS

// SetupSwagger configures the routes for OpenAPI specs and Swagger UI
func (s *HTTPServer) SetupSwagger(mux *http.ServeMux) {
	serveSpec := func(w http.ResponseWriter, r *http.Request) {
		data, err := swaggerJSON.ReadFile("docs/swagger.json")
		if err != nil {
			respondWithInternalError(w, err, "Failed to read swagger.json")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write(data); err != nil {
			recordSwaggerResponseWriteError(w, r.URL.Path, err)
		}
	}

	// Serve OpenAPI spec at new path
	mux.HandleFunc("/openapi/doc.json", serveSpec)

	// Keep legacy path for compatibility
	mux.HandleFunc("/swagger/doc.json", serveSpec)
}

func recordSwaggerResponseWriteError(w http.ResponseWriter, path string, err error) {
	if responseWideEvent(w) != nil {
		setWideEventError(w, "swagger_response_write_failed", err)
		return
	}

	logger.Error(
		"Failed to write swagger response",
		zap.String("path", path),
		zap.Error(err),
	)
}
