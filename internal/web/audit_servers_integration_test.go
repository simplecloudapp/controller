//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/server"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// The fixture's server is the first in timestamp-group.
const serverAuditIntegrationName = "timestamp-group-1"

// setTimestampServerProperties gives the fixture's server a property.
const setTimestampServerProperties = `UPDATE servers SET properties = '{"token": "secret"}' WHERE id = '40000000-0000-0000-0000-000000000001'`

type serverAuditIntegrationCase struct {
	name    string
	method  string
	handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	body    string
	// prepare runs before the request, for example to set properties.
	prepare string
}

func (c serverAuditIntegrationCase) serve(t *testing.T, scoped *HTTPNetworkScopedRequest, serverID pgtype.UUID) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), c.method, "/v0/servers?server_id="+serverID.String(), strings.NewReader(c.body))
	c.handler(scoped, recorder, request)
	return recorder
}

// withServerAuditFixture runs fn in a rolled-back transaction with the PATCH
// timestamp fixture and prepare applied.
func withServerAuditFixture(
	t *testing.T,
	prepare string,
	fn func(_ testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest),
) {
	t.Helper()
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		fixture, err := seedPatchTimestampFixture(t.Context(), database)
		require.NoError(t, err)
		if prepare != "" {
			_, err = database.Exec(t.Context(), prepare)
			require.NoError(t, err)
		}
		fn(database, fixture, newPatchTimestampRequest(t, database, fixture.networkID, time.Now()))
		return nil
	}))
}

// failNextServerAuditInsert makes scoped's next audit insert fail for real:
// it records an event under a fixed ID and makes the next event reuse it.
// It returns the existing event.
func failNextServerAuditInsert(t *testing.T, scoped *HTTPNetworkScopedRequest, serverID pgtype.UUID) db.AuditEvent {
	t.Helper()
	scoped.idGenerator = &auditIDGenerator{id: auditTestEventID}
	draft := serverActionAuditDraftForIntegration(serverID)
	require.NoError(t, scoped.recordAuditEvent(t.Context(), scoped.queries, draft))
	events := listAllAuditEvents(t, scoped)
	require.Len(t, events, 1)
	return events[0]
}

// serveInSavepoint serves c with a request bound to a savepoint of database,
// then rolls the savepoint back. A statement that fails outside the
// handler's own transactions, such as a deliberately failing audit insert,
// then leaves the fixture's transaction usable. configure sets up the
// savepoint's request before it is served.
func serveInSavepoint(
	t *testing.T,
	database testsupport.DBTX,
	fixture patchTimestampFixture,
	c serverAuditIntegrationCase,
	configure func(*HTTPNetworkScopedRequest),
) *httptest.ResponseRecorder {
	t.Helper()
	beginner, ok := database.(networkTransactionBeginner)
	require.True(t, ok, "integration database does not support nested transactions")
	savepoint, err := beginner.Begin(t.Context())
	require.NoError(t, err)
	scoped := newPatchTimestampRequest(t, savepoint, fixture.networkID, time.Now())
	configure(scoped)
	response := c.serve(t, scoped, fixture.serverID)
	require.NoError(t, savepoint.Rollback(t.Context()))
	return response
}

// serverActionAuditDraftForIntegration is an event unrelated to the request
// under test.
func serverActionAuditDraftForIntegration(serverID pgtype.UUID) audit.Draft {
	return audit.Draft{
		Action:   "servers.seed",
		Resource: audit.Resource{ID: serverID.String()},
	}
}

func TestServerWritesRecordAuditEvents(t *testing.T) {
	for _, test := range []struct {
		serverAuditIntegrationCase
		wantAction  string
		wantChanges string
		// wantFields lists the changed fields when the values are not checked.
		wantFields []string
	}{
		{
			serverAuditIntegrationCase: serverAuditIntegrationCase{
				name: "patch", method: http.MethodPatch, body: `{"max_players": 42}`,
				handler: (*HTTPNetworkScopedRequest).handlePatchServer,
			},
			wantAction:  "servers.update",
			wantChanges: `{"max_players": {"from": 20, "to": 42}}`,
		},
		{
			serverAuditIntegrationCase: serverAuditIntegrationCase{
				name: "delete", method: http.MethodDelete,
				handler: (*HTTPNetworkScopedRequest).handleDeleteServer,
				prepare: setTimestampServerProperties,
			},
			wantAction: "servers.delete",
			wantFields: []string{"server_group_id", "numerical_id", "min_memory", "max_memory", "max_players"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			withServerAuditFixture(t, test.prepare, func(_ testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
				response := test.serve(t, scoped, fixture.serverID)

				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				event := requireServerIntegrationAuditEvent(t, scoped, fixture.serverID, test.wantAction)
				if test.wantChanges != "" {
					require.JSONEq(t, test.wantChanges, string(event.Changes))
				}
				if test.wantFields != nil {
					requireAuditChangedFields(t, event, test.wantFields)
				}
				require.NotContains(t, string(event.Changes), "secret", "properties are not recorded")
			})
		})
	}
}

func TestServerPropertyWritesRecordNothing(t *testing.T) {
	for _, test := range []struct {
		serverAuditIntegrationCase
		wantProperties string
	}{
		{
			serverAuditIntegrationCase: serverAuditIntegrationCase{
				name: "replace", method: http.MethodPut, body: `{"properties": {"token": "secret"}}`,
				handler: (*HTTPNetworkScopedRequest).handleUpdateServerProperties,
			},
			wantProperties: `{"token": "secret"}`,
		},
		{
			serverAuditIntegrationCase: serverAuditIntegrationCase{
				name: "merge", method: http.MethodPatch, body: `{"properties": {"token": "secret"}}`,
				handler: (*HTTPNetworkScopedRequest).handlePatchServerProperties,
			},
			wantProperties: `{"token": "secret"}`,
		},
		{
			serverAuditIntegrationCase: serverAuditIntegrationCase{
				name: "delete", method: http.MethodDelete, body: `{"keys": ["token"]}`,
				handler: (*HTTPNetworkScopedRequest).handleDeleteServerProperties,
				prepare: setTimestampServerProperties,
			},
			wantProperties: `{}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			withServerAuditFixture(t, test.prepare, func(_ testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
				response := test.serve(t, scoped, fixture.serverID)

				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				stored, err := scoped.queries.GetServer(t.Context(), fixture.serverID)
				require.NoError(t, err)
				require.JSONEq(t, test.wantProperties, string(stored.Properties))
				require.Empty(t, listAllAuditEvents(t, scoped))
			})
		})
	}
}

// requireServerIntegrationAuditEvent checks that exactly one event was
// stored, by the fixture's API key, for action on the fixture's server.
func requireServerIntegrationAuditEvent(t *testing.T, scoped *HTTPNetworkScopedRequest, serverID pgtype.UUID, action string) db.AuditEvent {
	t.Helper()
	events := listAllAuditEvents(t, scoped)
	require.Len(t, events, 1)
	event := events[0]
	require.Equal(t, action, event.Action)
	require.Equal(t, "servers", event.ResourceType)
	require.Equal(t, serverID.String(), event.ResourceID)
	require.Equal(t, pgtype.Text{String: serverAuditIntegrationName, Valid: true}, event.ResourceName)
	require.Equal(t, "api_key", event.ActorType)
	require.Equal(t, patchTimestampAPIKeyID, event.ActorID)
	return event
}

func TestServerWritesRollBackWhenAuditFails(t *testing.T) {
	for _, test := range []serverAuditIntegrationCase{
		{name: "patch", method: http.MethodPatch, body: `{"max_players": 42}`, handler: (*HTTPNetworkScopedRequest).handlePatchServer},
		{name: "delete", method: http.MethodDelete, handler: (*HTTPNetworkScopedRequest).handleDeleteServer},
	} {
		t.Run(test.name, func(t *testing.T) {
			withServerAuditFixture(t, test.prepare, func(_ testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
				before, err := scoped.queries.GetServer(t.Context(), fixture.serverID)
				require.NoError(t, err)
				existing := failNextServerAuditInsert(t, scoped, fixture.serverID)

				response := test.serve(t, scoped, fixture.serverID)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				after, err := scoped.queries.GetServer(t.Context(), fixture.serverID)
				require.NoError(t, err, "the server must still exist")
				require.Equal(t, before, after, "the write must roll back with the failed audit insert")
				require.Equal(t, []db.AuditEvent{existing}, listAllAuditEvents(t, scoped))
			})
		})
	}
}

// unreadableServerProperties stores valid JSONB that is not the object
// properties are.
const unreadableServerProperties = `UPDATE servers SET properties = '["not an object"]' WHERE id = '40000000-0000-0000-0000-000000000001'`

func TestServerDeleteOfRowWithUnreadablePropertiesRecordsAuditEvent(t *testing.T) {
	withServerAuditFixture(t, unreadableServerProperties, func(_ testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
		response := serverAuditIntegrationCase{method: http.MethodDelete, handler: (*HTTPNetworkScopedRequest).handleDeleteServer}.
			serve(t, scoped, fixture.serverID)

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		_, err := scoped.queries.GetServer(t.Context(), fixture.serverID)
		require.ErrorIs(t, err, pgx.ErrNoRows)
		event := requireServerIntegrationAuditEvent(t, scoped, fixture.serverID, "servers.delete")
		requireAuditChangedFields(t, event, []string{"server_group_id", "numerical_id", "min_memory", "max_memory", "max_players"})
	})
}

func TestServerPropertiesReplaceRepairsUnreadableRow(t *testing.T) {
	withServerAuditFixture(t, unreadableServerProperties, func(_ testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
		replace := serverAuditIntegrationCase{
			method: http.MethodPut, body: `{"properties": {"token": "secret"}}`,
			handler: (*HTTPNetworkScopedRequest).handleUpdateServerProperties,
		}

		response := replace.serve(t, scoped, fixture.serverID)

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		repaired, err := scoped.queries.GetServer(t.Context(), fixture.serverID)
		require.NoError(t, err)
		require.JSONEq(t, `{"token": "secret"}`, string(repaired.Properties))
		require.Empty(t, listAllAuditEvents(t, scoped))
	})
}

func TestServerStopRecordsAuditEvent(t *testing.T) {
	stop := serverAuditIntegrationCase{method: http.MethodDelete, handler: (*HTTPNetworkScopedRequest).handleStopServer}
	withStopService := func(scoped *HTTPNetworkScopedRequest) *recordingStopDispatcher {
		dispatcher := &recordingStopDispatcher{}
		scoped.stopService = server.NewStopService(dispatcher, scoped.metadataStore, nil)
		return dispatcher
	}

	t.Run("success", func(t *testing.T) {
		withServerAuditFixture(t, "", func(_ testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
			dispatcher := withStopService(scoped)

			response := stop.serve(t, scoped, fixture.serverID)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			event := requireServerIntegrationAuditEvent(t, scoped, fixture.serverID, "servers.stop")
			require.Nil(t, event.Changes)
			require.Equal(t, []string{fixture.serverID.String()}, dispatcher.serverIDs)
		})
	})

	t.Run("already stopped records nothing", func(t *testing.T) {
		const stopped = `UPDATE servers SET state = 'STOPPED' WHERE id = '40000000-0000-0000-0000-000000000001'`
		withServerAuditFixture(t, stopped, func(_ testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
			dispatcher := withStopService(scoped)

			response := stop.serve(t, scoped, fixture.serverID)

			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.Empty(t, listAllAuditEvents(t, scoped))
			require.Empty(t, dispatcher.serverIDs)
		})
	})

	t.Run("audit failure stops nothing", func(t *testing.T) {
		withServerAuditFixture(t, "", func(_ testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
			dispatcher := withStopService(scoped)
			existing := failNextServerAuditInsert(t, scoped, fixture.serverID)

			response := stop.serve(t, scoped, fixture.serverID)

			require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
			after, err := scoped.queries.GetServer(t.Context(), fixture.serverID)
			require.NoError(t, err)
			require.Equal(t, "AVAILABLE", after.State, "the server must not move to STOPPING")
			require.Empty(t, dispatcher.serverIDs, "no stop request may go to NATS")
			require.Equal(t, []db.AuditEvent{existing}, listAllAuditEvents(t, scoped))
		})
	})
}

func TestServerWorkflowRecordsAuditEvent(t *testing.T) {
	const serverhostID = "60000000-0000-0000-0000-000000000001"
	runnable := []string{
		`INSERT INTO serverhosts (id, mc_network_id, host_name, maximum_memory, serverhost_gateway_slug)
		VALUES ('` + serverhostID + `', '10000000-0000-0000-0000-000000000001', 'audit-host', 16384, 'audit-host')`,
		`UPDATE servers SET serverhost_id = '` + serverhostID + `' WHERE id = '40000000-0000-0000-0000-000000000001'`,
		`UPDATE server_groups SET workflows_config = '{"when":{"start":[],"stop":[]},"manual":["backup"]}' WHERE id = '20000000-0000-0000-0000-000000000001'`,
	}
	for _, test := range []struct {
		name       string
		workflowID string
		wantStatus int
		wantAction string
	}{
		{name: "success", workflowID: "backup", wantStatus: http.StatusOK, wantAction: "servers.run_workflow"},
		{name: "unconfigured workflow records nothing", workflowID: "deploy", wantStatus: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			withServerAuditFixture(t, "", func(database testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
				for _, statement := range runnable {
					_, err := database.Exec(t.Context(), statement)
					require.NoError(t, err)
				}
				dispatcher := &recordingWorkflowDispatcher{}
				scoped.manualWorkflowService = server.NewManualWorkflowService(dispatcher)
				run := serverAuditIntegrationCase{
					method: http.MethodPost, body: `{"workflow_id": "` + test.workflowID + `"}`,
					handler: (*HTTPNetworkScopedRequest).handleExecuteServerWorkflow,
				}

				response := run.serve(t, scoped, fixture.serverID)

				require.Equal(t, test.wantStatus, response.Code, response.Body.String())
				if test.wantAction == "" {
					require.Empty(t, listAllAuditEvents(t, scoped))
					require.Empty(t, dispatcher.requests)
					return
				}
				event := requireServerIntegrationAuditEvent(t, scoped, fixture.serverID, test.wantAction)
				require.JSONEq(t, `{"workflow_id": {"from": null, "to": "backup"}}`, string(event.Changes))
				require.Len(t, dispatcher.requests, 1)
			})
		})
	}
}

func TestServerCommandRecordsAuditEventWithoutTheCommand(t *testing.T) {
	command := serverAuditIntegrationCase{
		method: http.MethodPost, body: `{"command": "` + auditTestConsoleCommand + `"}`,
		handler: (*HTTPNetworkScopedRequest).handleServerCommand,
	}

	t.Run("success", func(t *testing.T) {
		withServerAuditFixture(t, "", func(_ testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
			recorder, manager := newRecordingCommandNATS(t)
			scoped.natsManager = manager

			response := command.serve(t, scoped, fixture.serverID)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			event := requireServerIntegrationAuditEvent(t, scoped, fixture.serverID, "servers.send_command")
			require.Nil(t, event.Changes, "the command is never recorded")
			require.Len(t, recorder.published(t), 1)
		})
	})

	t.Run("audit failure publishes nothing", func(t *testing.T) {
		withServerAuditFixture(t, "", func(database testsupport.DBTX, fixture patchTimestampFixture, scoped *HTTPNetworkScopedRequest) {
			recorder, manager := newRecordingCommandNATS(t)
			existing := failNextServerAuditInsert(t, scoped, fixture.serverID)

			// The command records outside a transaction, so its failed insert
			// would abort the fixture's transaction; serve it in a savepoint.
			response := serveInSavepoint(t, database, fixture, command, func(inSavepoint *HTTPNetworkScopedRequest) {
				inSavepoint.natsManager = manager
				inSavepoint.idGenerator = scoped.idGenerator
			})

			require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
			require.Empty(t, recorder.published(t), "no command may go to NATS")
			require.Equal(t, []db.AuditEvent{existing}, listAllAuditEvents(t, scoped))
		})
	})
}
