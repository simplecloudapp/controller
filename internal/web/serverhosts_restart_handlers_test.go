package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"controller-v2/internal/models"
	"controller-v2/internal/serverhost"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// recordingRestartDispatcher records the restarts it is asked to send and
// what the database log held then. Serverhosts in failures do not
// acknowledge; every other one does.
type recordingRestartDispatcher struct {
	db       *scriptedHandlerDB
	failures map[string]string

	networkID     string
	serverhostIDs []string
	logAtDispatch []string
	ctxErr        error
}

func (d *recordingRestartDispatcher) DispatchRestarts(
	ctx context.Context,
	networkID string,
	serverhostIDs []string,
) []serverhost.RestartOutcome {
	d.ctxErr = ctx.Err()
	d.networkID = networkID
	d.serverhostIDs = append(d.serverhostIDs, serverhostIDs...)
	d.logAtDispatch = slices.Clone(d.db.log)
	outcomes := make([]serverhost.RestartOutcome, len(serverhostIDs))
	for i, id := range serverhostIDs {
		message, failed := d.failures[id]
		outcomes[i] = serverhost.RestartOutcome{Acknowledged: !failed, ErrorMessage: message}
	}
	return outcomes
}

// newRestartServerhostsRequest returns a scoped request on a database storing
// host-a and the deactivated host-b, and the dispatcher it restarts with.
func newRestartServerhostsRequest(t *testing.T) (*scriptedHandlerDB, *HTTPNetworkScopedRequest, *recordingRestartDispatcher) {
	t.Helper()
	hostA := restartTestServerhost(t, restartTestServerhostA, "host-a")
	hostB := restartTestServerhost(t, restartTestServerhostB, "host-b")
	hostB.DeactivatedAt = pgtype.Timestamptz{Time: auditTestTime, Valid: true}
	d := newScriptedHandlerDB(t)
	d.lists["GetServerHostsForNetwork"] = []any{hostA, hostB}
	dispatcher := &recordingRestartDispatcher{db: d}
	scoped := d.request()
	scoped.serverhostRestartDispatcher = dispatcher
	return d, scoped, dispatcher
}

func restartServerhostsCall(body string) scriptedHandlerCall {
	return scriptedHandlerCall{
		handler: (*HTTPNetworkScopedRequest).handleRestartServerhosts,
		method:  http.MethodPost,
		path:    "/v0/serverhosts/restart",
		body:    body,
	}
}

func restartServerhostsBody(t *testing.T, ids ...string) string {
	t.Helper()
	body, err := json.Marshal(models.RestartServerhostsRequest{ServerhostIDs: ids})
	require.NoError(t, err)
	return string(body)
}

func TestRestartServerhostsRecordsEachRestartBeforeDispatch(t *testing.T) {
	d, scoped, dispatcher := newRestartServerhostsRequest(t)
	dispatcher.failures = map[string]string{restartTestServerhostA: "serverhost is not connected or does not support restarts"}

	response := restartServerhostsCall(restartServerhostsBody(t,
		restartTestServerhostB, restartTestServerhostA, strings.ToUpper(restartTestServerhostB),
	)).serve(t, scoped)

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, []string{"GetServerHostsForNetwork", "InsertAuditEvents"}, d.log, "one insert for every restart")
	require.Equal(t, d.log, dispatcher.logAtDispatch, "the events are recorded before any restart is sent")
	require.Equal(t, auditTestNetworkID, dispatcher.networkID)
	require.Equal(t, []string{restartTestServerhostB, restartTestServerhostA}, dispatcher.serverhostIDs,
		"each serverhost is asked once, in request order")

	require.Len(t, d.audits, 2)
	for i, want := range []struct{ id, name string }{
		{restartTestServerhostB, "host-b"},
		{restartTestServerhostA, "host-a"},
	} {
		event := d.audits[i]
		require.Equal(t, "serverhosts.restart", event.Action)
		require.Equal(t, "serverhosts", event.ResourceType)
		require.Equal(t, want.id, event.ResourceID)
		require.Equal(t, pgtype.Text{String: want.name, Valid: true}, event.ResourceName)
		require.Equal(t, "user-1", event.ActorID)
		require.Nil(t, event.Changes)
	}

	var body models.RestartServerhostsResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	require.Equal(t, []models.ServerhostRestartResult{
		{ServerhostID: restartTestServerhostB, HostName: "host-b", Acknowledged: true},
		{ServerhostID: restartTestServerhostA, HostName: "host-a", Error: "serverhost is not connected or does not support restarts"},
	}, body.Results)
}

func TestRestartServerhostsSendsRecordedRestartsWhenTheClientDisconnects(t *testing.T) {
	_, scoped, dispatcher := newRestartServerhostsRequest(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v0/serverhosts/restart",
		strings.NewReader(restartServerhostsBody(t, restartTestServerhostA)))

	scoped.handleRestartServerhosts(httptest.NewRecorder(), request)

	require.Equal(t, []string{restartTestServerhostA}, dispatcher.serverhostIDs)
	require.NoError(t, dispatcher.ctxErr, "a recorded restart must still be sent after the client is gone")
}

func TestRestartServerhostsRejectsInvalidRequestsBeforeLookingUpServerhosts(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
	}{
		{name: "no body", body: ``},
		{name: "no serverhost IDs", body: `{}`},
		{name: "empty serverhost IDs", body: `{"serverhost_ids": []}`},
		{name: "invalid serverhost ID", body: `{"serverhost_ids": ["` + restartTestServerhostA + `", "not-a-uuid"]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, scoped, dispatcher := newRestartServerhostsRequest(t)

			response := restartServerhostsCall(test.body).serve(t, scoped)

			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.Empty(t, d.log)
			require.Empty(t, dispatcher.serverhostIDs)
		})
	}
}

func TestRestartServerhostsRestartsNothingWhenAnyServerhostIsUnknown(t *testing.T) {
	d, scoped, dispatcher := newRestartServerhostsRequest(t)

	response := restartServerhostsCall(restartServerhostsBody(t,
		restartTestServerhostA, restartTestUnknownA, restartTestUnknownB,
	)).serve(t, scoped)

	require.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), restartTestUnknownA+", "+restartTestUnknownB)
	require.NotContains(t, response.Body.String(), restartTestServerhostA)
	require.Equal(t, []string{"GetServerHostsForNetwork"}, d.log)
	require.Empty(t, d.audits)
	require.Empty(t, dispatcher.serverhostIDs, "no restart may go to NATS")
}

func TestRestartServerhostsSendsNothingWhenRecordingFails(t *testing.T) {
	d, scoped, dispatcher := newRestartServerhostsRequest(t)
	d.failAuditInserts()

	response := restartServerhostsCall(restartServerhostsBody(t, restartTestServerhostA)).serve(t, scoped)

	require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
	require.Equal(t, []string{"GetServerHostsForNetwork", "InsertAuditEvents"}, d.log)
	require.Empty(t, dispatcher.serverhostIDs, "no restart may go to NATS")
}

func TestRestartServerhostsSendsNothingWhenServerhostsCannotBeListed(t *testing.T) {
	d, scoped, dispatcher := newRestartServerhostsRequest(t)
	d.errs["GetServerHostsForNetwork"] = errors.New("database unavailable")

	response := restartServerhostsCall(restartServerhostsBody(t, restartTestServerhostA)).serve(t, scoped)

	require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
	require.Empty(t, d.audits)
	require.Empty(t, dispatcher.serverhostIDs)
}
