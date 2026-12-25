package web

import (
	"net/http"

	"controller-v2/internal/logger"
	"controller-v2/internal/networkstate"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

func isWriteMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// Write handlers start the response after commit. The revision read here
// can also cover a later write that committed in the meantime.
type revisionHeaderWriter struct {
	http.ResponseWriter
	request        *http.Request
	commitReporter networkstate.CommitReporter
	networkID      pgtype.UUID
	started        bool
}

func newRevisionHeaderWriter(
	request *http.Request,
	writer http.ResponseWriter,
	commitReporter networkstate.CommitReporter,
	networkID pgtype.UUID,
) *revisionHeaderWriter {
	return &revisionHeaderWriter{
		ResponseWriter: writer,
		request:        request,
		commitReporter: commitReporter,
		networkID:      networkID,
	}
}

// WriteHeader must set both headers before sending the status. If the head
// read fails, the write still succeeded. The missing revision tells the
// writing client to reload before answering from its copy again.
func (w *revisionHeaderWriter) WriteHeader(statusCode int) {
	if !w.started {
		w.started = true
		if statusCode >= 200 && statusCode < 300 {
			head, err := w.commitReporter.ReportCommit(w.request.Context(), w.networkID)
			if err != nil {
				logger.Warn("network state revision headers left out",
					zap.String("network_id", w.networkID.String()),
					zap.Error(err))
			} else {
				head.SetHeaders(w.Header())
			}
		}
	}
	w.ResponseWriter.WriteHeader(statusCode)
}

// Write starts a 200 response first, as net/http would.
func (w *revisionHeaderWriter) Write(data []byte) (int, error) {
	if !w.started {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}

// WideEvent returns the request-wide event of the wrapped writer.
func (w *revisionHeaderWriter) WideEvent() *wideevent.WideEvent {
	return responseWideEvent(w.ResponseWriter)
}

// Unwrap exposes the wrapped writer to net/http.ResponseController.
func (w *revisionHeaderWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
