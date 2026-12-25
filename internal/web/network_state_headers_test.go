package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"controller-v2/internal/networkstate"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

type recordingCommitReporter struct {
	head     networkstate.Head
	err      error
	reported []pgtype.UUID
}

func (r *recordingCommitReporter) ReportCommit(_ context.Context, networkID pgtype.UUID) (networkstate.Head, error) {
	r.reported = append(r.reported, networkID)
	return r.head, r.err
}

var writtenNetworkID = pgtype.UUID{Bytes: [16]byte{15: 0x77}, Valid: true}

func newWriteRequest(t *testing.T) *http.Request {
	t.Helper()
	return httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v0/servers", nil)
}

// Result captures the headers sent to the client. The recorder's live map
// can also contain headers set after the response started.
func sentHeaders(t *testing.T, recorder *httptest.ResponseRecorder) http.Header {
	t.Helper()
	response := recorder.Result()
	require.NoError(t, response.Body.Close())
	return response.Header
}

func TestRevisionHeadersMarkASuccessfulWriteAndReportItsCommitOnce(t *testing.T) {
	commitReporter := &recordingCommitReporter{head: networkstate.Head{HistoryID: 18446744073709551614, Revision: 812}}
	recorder := httptest.NewRecorder()
	writer := newRevisionHeaderWriter(newWriteRequest(t), recorder, commitReporter, writtenNetworkID)

	writer.WriteHeader(http.StatusCreated)
	_, err := writer.Write([]byte(`{}`))

	require.NoError(t, err)
	headers := sentHeaders(t, recorder)
	require.Equal(t, "18446744073709551614", headers.Get(networkstate.HistoryIDHeader))
	require.Equal(t, "812", headers.Get(networkstate.RevisionHeader))
	require.Equal(t, []pgtype.UUID{writtenNetworkID}, commitReporter.reported)
}

func TestRevisionHeadersMarkAWriteThatOnlyWritesABody(t *testing.T) {
	commitReporter := &recordingCommitReporter{head: networkstate.Head{HistoryID: 1, Revision: 3}}
	recorder := httptest.NewRecorder()
	writer := newRevisionHeaderWriter(newWriteRequest(t), recorder, commitReporter, writtenNetworkID)

	_, err := writer.Write([]byte(`{}`))

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, recorder.Code)
	headers := sentHeaders(t, recorder)
	require.Equal(t, "3", headers.Get(networkstate.RevisionHeader))
}

func TestRevisionHeadersStayOffAFailedWriteThatReportsNoCommit(t *testing.T) {
	commitReporter := &recordingCommitReporter{head: networkstate.Head{HistoryID: 1, Revision: 3}}
	recorder := httptest.NewRecorder()
	writer := newRevisionHeaderWriter(newWriteRequest(t), recorder, commitReporter, writtenNetworkID)

	respondWithError(writer, http.StatusConflict, "conflict")

	headers := sentHeaders(t, recorder)
	require.Empty(t, headers.Get(networkstate.HistoryIDHeader))
	require.Empty(t, headers.Get(networkstate.RevisionHeader))
	require.Empty(t, commitReporter.reported)
}

func TestRevisionHeadersStayOffWhenTheCommitReportFails(t *testing.T) {
	commitReporter := &recordingCommitReporter{err: errors.New("database down")}
	recorder := httptest.NewRecorder()
	writer := newRevisionHeaderWriter(newWriteRequest(t), recorder, commitReporter, writtenNetworkID)

	respondWithJSON(writer, http.StatusOK, map[string]string{"ok": "yes"})

	require.Equal(t, http.StatusOK, recorder.Code, "the write succeeded, so the response does too")
	headers := sentHeaders(t, recorder)
	require.Empty(t, headers.Get(networkstate.HistoryIDHeader))
	require.Empty(t, headers.Get(networkstate.RevisionHeader))
}

func TestRevisionHeaderWriterKeepsTheWideEvent(t *testing.T) {
	event := wideevent.NewHTTPEvent(http.MethodPost, "/v0/servers")
	capture := NewResponseCapture(httptest.NewRecorder(), event)
	writer := newRevisionHeaderWriter(newWriteRequest(t), capture, &recordingCommitReporter{}, writtenNetworkID)

	require.Same(t, event, responseWideEvent(writer))
}
