package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/cache"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/logger"
	natspkg "controller-v2/internal/nats"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/server"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// serverHandlerDB fakes the queries the server handlers run. It is its own
// transaction, so log shows every statement by its sqlc query name in order,
// together with Begin, Commit, and Rollback.
type serverHandlerDB struct {
	pgx.Tx
	t *testing.T

	// server is the stored row. Writes update it.
	server db.Server
	// group owns server; lookups of any other group find nothing.
	group db.ServerGroup
	// lockMissing makes the row-locking lookup find nothing, as when the
	// server was deleted after the handler's first lookup.
	lockMissing bool
	// beforeTransition runs just before the transition to STOPPING, for
	// example to stand in for a concurrent writer.
	beforeTransition func()
	auditErr         error
	// statusCache is the scope's server status cache, if any.
	statusCache cache.Store

	// committed is server as of the last commit; Rollback restores it.
	committed db.Server
	log       []string
	audits    []db.InsertAuditEventParams
}

func newServerHandlerDB(t *testing.T) *serverHandlerDB {
	t.Helper()
	return &serverHandlerDB{t: t, server: auditTestServer(t), group: auditTestServerGroup(t)}
}

// request returns a scoped request on d for a JWT user with full permissions.
func (d *serverHandlerDB) request() *HTTPNetworkScopedRequest {
	d.t.Helper()
	scope, err := networkscope.NewFactory(d, d.statusCache).ForNetwork(auditTestNetworkID)
	require.NoError(d.t, err)
	store := cache.NewMemoryStore(time.Minute, 20)
	d.t.Cleanup(func() { require.NoError(d.t, store.Close()) })
	claims := claimsWithPermissions(auditTestNetworkID, []auth.Permission{{Resource: string(auth.ResourceAll), Action: string(auth.ActionAll)}})
	claims.ID = "user-1"
	claims.Email = "alice@example.com"
	return &HTTPNetworkScopedRequest{
		networkID:     auditTestNetworkID,
		scope:         scope,
		queries:       scope.Queries(),
		txBeginner:    d,
		publisher:     events.NewEventPublisher(nil, nil, nil),
		metricsStore:  cache.NewMetricsStore(store, time.Minute),
		metadataStore: cache.NewMetadataStore(store, time.Minute),
		authResult:    AuthResult{UserID: "user-1", AuthMethod: "jwt", Claims: claims},
		clock:         clock.NewFixed(auditTestTime),
		idGenerator:   &auditIDGenerator{id: auditTestEventID},
		requestID:     "request-1",
	}
}

func (d *serverHandlerDB) Begin(context.Context) (pgx.Tx, error) {
	d.log = append(d.log, "Begin")
	d.committed = d.server
	return d, nil
}

func (d *serverHandlerDB) Commit(context.Context) error {
	d.log = append(d.log, "Commit")
	d.committed = d.server
	return nil
}

func (d *serverHandlerDB) Rollback(context.Context) error {
	d.log = append(d.log, "Rollback")
	d.server = d.committed
	return nil
}

func (d *serverHandlerDB) logQuery(query string) string {
	match := sqlcQueryName.FindStringSubmatch(query)
	if match == nil {
		d.t.Errorf("query without a sqlc name: %s", query)
		return ""
	}
	d.log = append(d.log, match[1])
	return match[1]
}

func (d *serverHandlerDB) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	switch name := d.logQuery(query); name {
	case "InsertAuditEvent":
		var params db.InsertAuditEventParams
		setFieldsFromArgs(d.t, &params, args)
		d.audits = append(d.audits, params)
		return pgconn.NewCommandTag("INSERT 0 1"), d.auditErr
	case "DeleteServerByNetwork":
		return pgconn.NewCommandTag("DELETE 1"), nil
	case "TransitionServerToStoppingByNetwork":
		if d.beforeTransition != nil {
			d.beforeTransition()
		}
		switch d.server.State {
		case util.ServerStateStopping, util.ServerStateCleanup, util.ServerStateStopped:
			return pgconn.NewCommandTag("UPDATE 0"), nil
		}
		d.server.State = util.ServerStateStopping
		return pgconn.NewCommandTag("UPDATE 1"), nil
	case "UpdateServerPropertiesByNetwork":
		var params db.UpdateServerPropertiesByNetworkParams
		setFieldsFromArgs(d.t, &params, args)
		d.server.Properties = params.Properties
		return pgconn.NewCommandTag("UPDATE 1"), nil
	default:
		d.t.Errorf("unexpected exec %s", name)
		return pgconn.CommandTag{}, fmt.Errorf("unexpected exec %s", name)
	}
}

func (d *serverHandlerDB) Query(_ context.Context, query string, _ ...any) (pgx.Rows, error) {
	switch name := d.logQuery(query); name {
	case "GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork":
		return &reflectRows{}, nil
	default:
		d.t.Errorf("unexpected query %s", name)
		return nil, fmt.Errorf("unexpected query %s", name)
	}
}

func (d *serverHandlerDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	if strings.Contains(query, "-- name: GetNetworkPasswordName ") {
		return reflectRow{err: errors.New("the tests use a JWT user")}
	}
	switch name := d.logQuery(query); name {
	case "GetServerByUniqueIdAndNetwork":
		return reflectRow{value: d.server}
	case "GetServerByUniqueIdAndNetworkForUpdate":
		if d.lockMissing {
			return reflectRow{err: pgx.ErrNoRows}
		}
		return reflectRow{value: d.server}
	case "PatchServerByNetwork":
		var params db.PatchServerByNetworkParams
		setFieldsFromArgs(d.t, &params, args)
		d.server.MinMemory = params.MinMemory
		d.server.MaxMemory = params.MaxMemory
		d.server.MaxPlayers = params.MaxPlayers
		d.server.Properties = params.Properties
		d.server.State = params.State
		return reflectRow{value: d.server}
	case "GetServerWithDetailsByNetwork":
		return reflectRow{value: db.GetServerWithDetailsByNetworkRow{
			ID:            d.server.ID,
			McNetworkID:   d.server.McNetworkID,
			ServerGroupID: d.server.ServerGroupID,
			ServerhostID:  d.server.ServerhostID,
			NumericalID:   d.server.NumericalID,
			MinMemory:     d.server.MinMemory,
			MaxMemory:     d.server.MaxMemory,
			MaxPlayers:    d.server.MaxPlayers,
			Properties:    d.server.Properties,
			State:         d.server.State,
		}}
	case "GetServerGroupByIDAndNetwork":
		if args[0] != d.group.ID {
			return reflectRow{err: pgx.ErrNoRows}
		}
		return reflectRow{value: d.group}
	default:
		d.t.Errorf("unexpected query row %s", name)
		return reflectRow{err: fmt.Errorf("unexpected query row %s", name)}
	}
}

type serverHandlerCall struct {
	handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	method  string
	query   string
	body    string
}

func (c serverHandlerCall) serve(t *testing.T, s *HTTPNetworkScopedRequest) *httptest.ResponseRecorder {
	t.Helper()
	return c.serveWithContext(t.Context(), t, s)
}

func (c serverHandlerCall) serveWithContext(ctx context.Context, t *testing.T, s *HTTPNetworkScopedRequest) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(ctx, c.method, "/v0/servers?"+c.query, strings.NewReader(c.body))
	c.handler(s, recorder, request)
	return recorder
}

const auditTestServerQuery = "server_id=" + auditTestServerID

var (
	patchServerCall  = serverHandlerCall{handler: (*HTTPNetworkScopedRequest).handlePatchServer, method: http.MethodPatch, query: auditTestServerQuery, body: `{"max_players": 40}`}
	deleteServerCall = serverHandlerCall{handler: (*HTTPNetworkScopedRequest).handleDeleteServer, method: http.MethodDelete, query: auditTestServerQuery}
)

// requireServerAuditEvent checks that exactly one event was recorded, by the
// request's caller, for action on the test server, and returns it.
func requireServerAuditEvent(t *testing.T, d *serverHandlerDB, action, name string) db.InsertAuditEventParams {
	t.Helper()
	require.Len(t, d.audits, 1)
	event := d.audits[0]
	require.Equal(t, action, event.Action)
	require.Equal(t, "servers", event.ResourceType)
	require.Equal(t, auditTestServerID, event.ResourceID)
	require.Equal(t, name, event.ResourceName.String)
	require.Equal(t, "user", event.ActorType)
	require.Equal(t, "user-1", event.ActorID)
	require.Equal(t, "request-1", event.RequestID)
	return event
}

// requireNoServerSecrets checks that no redacted value reached a recorded
// event.
func requireNoServerSecrets(t *testing.T, d *serverHandlerDB) {
	t.Helper()
	for _, event := range d.audits {
		encoded, err := json.Marshal(event)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), auditTestSecretProperty)
	}
}

// requireServerAuditChangedFields checks that changes changed exactly want.
func requireServerAuditChangedFields(t *testing.T, changes json.RawMessage, want []string) {
	t.Helper()
	var decoded map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(changes, &decoded))
	require.ElementsMatch(t, want, slices.Collect(maps.Keys(decoded)))
}

func TestServerWriteHandlersRecordAuditEvents(t *testing.T) {
	t.Run("patch", func(t *testing.T) {
		d := newServerHandlerDB(t)

		response := patchServerCall.serve(t, d.request())

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, []string{
			"GetServerByUniqueIdAndNetwork",
			"Begin", "GetServerByUniqueIdAndNetworkForUpdate", "PatchServerByNetwork", "GetServerWithDetailsByNetwork",
			"GetServerGroupByIDAndNetwork", "GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork",
			"GetServerGroupByIDAndNetwork", "InsertAuditEvent", "Commit",
		}, d.log)
		event := requireServerAuditEvent(t, d, "servers.update", "lobby-3")
		require.JSONEq(t, `{"max_players": {"from": 20, "to": 40}}`, string(event.Changes))
	})

	t.Run("patch that changes nothing records nothing", func(t *testing.T) {
		d := newServerHandlerDB(t)
		call := patchServerCall
		call.body = `{}`

		response := call.serve(t, d.request())

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Empty(t, d.audits)
	})

	t.Run("patch that changes only properties records nothing", func(t *testing.T) {
		d := newServerHandlerDB(t)
		call := patchServerCall
		call.body = `{"properties": {"token": "rotated"}}`

		response := call.serve(t, d.request())

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Contains(t, string(d.server.Properties), `"token":"rotated"`)
		require.Contains(t, d.log, "Commit")
		require.Empty(t, d.audits)
	})

	t.Run("delete records every field", func(t *testing.T) {
		d := newServerHandlerDB(t)

		response := deleteServerCall.serve(t, d.request())

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, []string{
			"GetServerByUniqueIdAndNetwork",
			"Begin", "GetServerByUniqueIdAndNetworkForUpdate", "DeleteServerByNetwork",
			"GetServerGroupByIDAndNetwork", "InsertAuditEvent", "Commit",
		}, d.log)
		event := requireServerAuditEvent(t, d, "servers.delete", "lobby-3")
		// The test server has no persistent server, so every other field is recorded.
		requireServerAuditChangedFields(t, event.Changes, slices.DeleteFunc(
			slices.Collect(maps.Keys(serverAuditFields)),
			func(name string) bool { return name == "persistent_server_id" },
		))
		requireNoServerSecrets(t, d)
	})

	t.Run("delete a server whose group is gone", func(t *testing.T) {
		d := newServerHandlerDB(t)
		d.group.ID = mustScanUUID(t, auditTestBlueprintID)

		response := deleteServerCall.serve(t, d.request())

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		requireServerAuditEvent(t, d, "servers.delete", "server-3")
	})
}

// serverDeleteInvalidationLog logs each status cache delete in log as
// "invalidate".
type serverDeleteInvalidationLog struct {
	cache.Store
	log *[]string
}

func (s serverDeleteInvalidationLog) Delete(ctx context.Context, key string) error {
	*s.log = append(*s.log, "invalidate")
	return s.Store.Delete(ctx, key)
}

func TestServerDeleteInvalidatesStatusCacheOnlyAfterCommit(t *testing.T) {
	d := newServerHandlerDB(t)
	store := cache.NewMemoryStore(time.Minute, 10)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	d.statusCache = serverDeleteInvalidationLog{Store: store, log: &d.log}

	response := deleteServerCall.serve(t, d.request())

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, []string{
		"GetServerByUniqueIdAndNetwork",
		"Begin", "GetServerByUniqueIdAndNetworkForUpdate", "DeleteServerByNetwork",
		"GetServerGroupByIDAndNetwork", "InsertAuditEvent", "Commit", "invalidate",
	}, d.log, "no cache I/O while the transaction holds the row lock")
}

func TestServerWriteHandlersRecordNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name       string
		call       serverHandlerCall
		setup      func(*serverHandlerDB)
		wantStatus int
	}{
		{
			name:       "patch with invalid memory",
			call:       serverHandlerCall{handler: patchServerCall.handler, method: http.MethodPatch, query: auditTestServerQuery, body: `{"max_memory": 0}`},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "patch with an invalid state",
			call:       serverHandlerCall{handler: patchServerCall.handler, method: http.MethodPatch, query: auditTestServerQuery, body: `{"state": "EXPLODED"}`},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "delete with an invalid server ID",
			call:       serverHandlerCall{handler: deleteServerCall.handler, method: http.MethodDelete, query: "server_id=not-a-uuid"},
			wantStatus: http.StatusBadRequest,
		},
		{
			// Before auditing, deleting a row that was already gone returned 200.
			name:       "delete a server deleted concurrently",
			call:       deleteServerCall,
			setup:      func(d *serverHandlerDB) { d.lockMissing = true },
			wantStatus: http.StatusNotFound,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newServerHandlerDB(t)
			if test.setup != nil {
				test.setup(d)
			}

			response := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.NotContains(t, d.log, "Commit")
			require.NotContains(t, d.log, "DeleteServerByNetwork")
		})
	}
}

var serverPropertyCalls = []serverHandlerCall{
	{handler: (*HTTPNetworkScopedRequest).handleUpdateServerProperties, method: http.MethodPut, query: auditTestServerQuery, body: `{"properties": {"token": "new"}}`},
	{handler: (*HTTPNetworkScopedRequest).handlePatchServerProperties, method: http.MethodPatch, query: auditTestServerQuery, body: `{"properties": {"token": "new"}}`},
	{handler: (*HTTPNetworkScopedRequest).handleDeleteServerProperties, method: http.MethodDelete, query: auditTestServerQuery, body: `{"keys": ["token"]}`},
}

func TestServerPropertyHandlersRecordNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name string
		call serverHandlerCall
	}{
		{
			name: "replace with a malformed body",
			call: serverHandlerCall{handler: serverPropertyCalls[0].handler, method: http.MethodPut, query: auditTestServerQuery, body: `{"properties": [`},
		},
		{
			name: "merge without a server ID",
			call: serverHandlerCall{handler: serverPropertyCalls[1].handler, method: http.MethodPatch, body: `{"properties": {}}`},
		},
		{
			name: "delete without keys",
			call: serverHandlerCall{handler: serverPropertyCalls[2].handler, method: http.MethodDelete, query: auditTestServerQuery, body: `{"keys": []}`},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newServerHandlerDB(t)

			response := test.call.serve(t, d.request())

			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.Empty(t, d.log, "rejected before touching the database")
		})
	}
}

func TestServerPropertyHandlersRecordNothing(t *testing.T) {
	for _, call := range serverPropertyCalls {
		t.Run(call.method, func(t *testing.T) {
			d := newServerHandlerDB(t)

			response := call.serve(t, d.request())

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Contains(t, d.log, "Commit")
			require.NotContains(t, d.log, "InsertAuditEvent")
			require.Empty(t, d.audits)
		})
	}
}

func TestStopServerRecordsAuditEventWithTheTransition(t *testing.T) {
	stopCall := serverHandlerCall{handler: (*HTTPNetworkScopedRequest).handleStopServer, method: http.MethodDelete, query: auditTestServerQuery}
	newStopRequest := func(t *testing.T, d *serverHandlerDB) (*HTTPNetworkScopedRequest, *recordingStopDispatcher) {
		t.Helper()
		dispatcher := &recordingStopDispatcher{}
		scoped := d.request()
		scoped.stopService = server.NewStopService(dispatcher, scoped.metadataStore, nil)
		return scoped, dispatcher
	}
	lookups := []string{"GetServerByUniqueIdAndNetwork", "GetServerByUniqueIdAndNetwork"}

	t.Run("success", func(t *testing.T) {
		d := newServerHandlerDB(t)
		scoped, dispatcher := newStopRequest(t, d)

		response := stopCall.serve(t, scoped)

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, append(slices.Clone(lookups),
			"Begin", "TransitionServerToStoppingByNetwork", "GetServerGroupByIDAndNetwork", "InsertAuditEvent", "Commit",
		), d.log, "the event is recorded in the transition's transaction")
		event := requireServerAuditEvent(t, d, "servers.stop", "lobby-3")
		require.Nil(t, event.Changes)
		require.Equal(t, util.ServerStateStopping, d.server.State)
		require.Equal(t, []string{auditTestServerID}, dispatcher.serverIDs)
	})

	t.Run("audit failure stops nothing", func(t *testing.T) {
		d := newServerHandlerDB(t)
		d.auditErr = errors.New("audit insert failed")
		scoped, dispatcher := newStopRequest(t, d)

		requireAuditFailureReported(t, scoped, auditHandlerCall{
			handler: stopCall.handler, method: stopCall.method, path: "/v0/servers?" + stopCall.query, body: stopCall.body,
		})

		require.Equal(t, append(slices.Clone(lookups),
			"Begin", "TransitionServerToStoppingByNetwork", "GetServerGroupByIDAndNetwork", "InsertAuditEvent", "Rollback",
		), d.log)
		require.Equal(t, "AVAILABLE", d.server.State, "the transition rolls back with the failed insert")
		require.Empty(t, dispatcher.serverIDs, "no stop request may go to NATS")
	})

	t.Run("lost transition race records nothing", func(t *testing.T) {
		d := newServerHandlerDB(t)
		// Another stop moves the server to STOPPING after both lookups.
		d.beforeTransition = func() { d.server.State = util.ServerStateStopping }
		scoped, dispatcher := newStopRequest(t, d)

		response := stopCall.serve(t, scoped)

		require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		require.Equal(t, append(slices.Clone(lookups), "Begin", "TransitionServerToStoppingByNetwork", "Commit"), d.log)
		require.Empty(t, d.audits)
		require.Empty(t, dispatcher.serverIDs)
	})

	for _, test := range []struct {
		name       string
		query      string
		state      string
		wantStatus int
	}{
		{name: "already stopping", query: auditTestServerQuery, state: util.ServerStateStopping, wantStatus: http.StatusBadRequest},
		{name: "already stopped", query: auditTestServerQuery, state: util.ServerStateStopped, wantStatus: http.StatusBadRequest},
		{name: "invalid server ID", query: "server_id=not-a-uuid", state: "AVAILABLE", wantStatus: http.StatusBadRequest},
	} {
		t.Run(test.name+" records nothing", func(t *testing.T) {
			d := newServerHandlerDB(t)
			d.server.State = test.state
			scoped, dispatcher := newStopRequest(t, d)
			call := stopCall
			call.query = test.query

			response := call.serve(t, scoped)

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.NotContains(t, d.log, "Begin")
			require.Empty(t, dispatcher.serverIDs)
		})
	}
}

func TestExecuteServerWorkflowRecordsAuditEventBeforeDispatch(t *testing.T) {
	newWorkflowRequest := func(t *testing.T, d *serverHandlerDB) (*HTTPNetworkScopedRequest, *recordingWorkflowDispatcher) {
		t.Helper()
		dispatcher := &recordingWorkflowDispatcher{}
		scoped := d.request()
		scoped.manualWorkflowService = server.NewManualWorkflowService(dispatcher)
		return scoped, dispatcher
	}
	workflowCall := func(workflowID string) serverHandlerCall {
		return serverHandlerCall{
			handler: (*HTTPNetworkScopedRequest).handleExecuteServerWorkflow,
			method:  http.MethodPost,
			query:   auditTestServerQuery,
			body:    `{"workflow_id": "` + workflowID + `"}`,
		}
	}
	lookups := []string{
		"GetServerByUniqueIdAndNetwork", "GetServerByUniqueIdAndNetwork", "GetServerGroupByIDAndNetwork",
		"GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork",
		"GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork",
		"GetServerGroupByIDAndNetwork",
	}

	t.Run("success", func(t *testing.T) {
		d := newServerHandlerDB(t)
		scoped, dispatcher := newWorkflowRequest(t, d)

		response := workflowCall(" backup ").serve(t, scoped)

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, append(slices.Clone(lookups), "InsertAuditEvent"), d.log)
		event := requireServerAuditEvent(t, d, "servers.run_workflow", "lobby-3")
		require.JSONEq(t, `{"workflow_id": {"from": null, "to": "backup"}}`, string(event.Changes))
		require.Len(t, dispatcher.requests, 1)
	})

	t.Run("audit failure dispatches nothing", func(t *testing.T) {
		d := newServerHandlerDB(t)
		d.auditErr = errors.New("audit insert failed")
		scoped, dispatcher := newWorkflowRequest(t, d)
		call := workflowCall("backup")

		requireAuditFailureReported(t, scoped, auditHandlerCall{
			handler: call.handler, method: call.method, path: "/v0/servers?" + call.query, body: call.body,
		})

		require.Equal(t, append(slices.Clone(lookups), "InsertAuditEvent"), d.log)
		require.Empty(t, dispatcher.requests, "no workflow request may go to NATS")
	})

	for _, test := range []struct {
		name       string
		workflowID string
		state      string
	}{
		{name: "missing workflow ID", workflowID: " ", state: "AVAILABLE"},
		{name: "workflow not configured for manual runs", workflowID: "deploy", state: "AVAILABLE"},
		{name: "server not running", workflowID: "backup", state: util.ServerStateStopped},
	} {
		t.Run(test.name+" records nothing", func(t *testing.T) {
			d := newServerHandlerDB(t)
			d.server.State = test.state
			scoped, dispatcher := newWorkflowRequest(t, d)

			response := workflowCall(test.workflowID).serve(t, scoped)

			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.Empty(t, dispatcher.requests)
		})
	}
}

// auditTestConsoleCommand stands for a console command holding a password.
const auditTestConsoleCommand = "authme register console-password-value console-password-value"

// recordingCommandNATS is an in-process NATS server that records every
// publication.
type recordingCommandNATS struct {
	connection *natsgo.Conn

	mu           sync.Mutex
	publications []recordedCommandPublication
}

type recordedCommandPublication struct {
	subject string
	payload string
}

// newRecordingCommandNATS returns a recorder and a connection manager that
// publishes to it.
func newRecordingCommandNATS(t *testing.T) (*recordingCommandNATS, *natspkg.ConnectionManager) {
	t.Helper()
	// The connection manager's NATS callbacks log from their own goroutines,
	// and the shared logger initializes lazily without synchronizing that
	// first check. Initialize it here, before any callback goroutine exists.
	logger.Get()
	recorder := &recordingCommandNATS{}
	connection, err := natsgo.Connect(natsgo.DefaultURL, natsgo.InProcessServer(recorder), natsgo.NoReconnect())
	require.NoError(t, err)
	manager := natspkg.NewConnectionManager(connection)
	t.Cleanup(manager.Close)
	recorder.connection = connection
	return recorder, manager
}

func (r *recordingCommandNATS) InProcessConn() (net.Conn, error) {
	client, server := net.Pipe()
	go r.serve(server)
	return client, nil
}

func (r *recordingCommandNATS) serve(connection net.Conn) {
	defer func() { _ = connection.Close() }()
	_, _ = io.WriteString(connection, "INFO {\"server_id\":\"command-test\",\"version\":\"1.0.0\",\"proto\":1,\"max_payload\":1048576,\"headers\":true}\r\n")
	reader := bufio.NewReader(connection)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "PING":
			_, _ = io.WriteString(connection, "PONG\r\n")
		case "PUB":
			size, err := strconv.Atoi(fields[len(fields)-1])
			if err != nil {
				return
			}
			payload := make([]byte, size+2)
			if _, err := io.ReadFull(reader, payload); err != nil {
				return
			}
			r.mu.Lock()
			r.publications = append(r.publications, recordedCommandPublication{subject: fields[1], payload: string(payload[:size])})
			r.mu.Unlock()
		case "HPUB":
			headerSize, err := strconv.Atoi(fields[len(fields)-2])
			if err != nil {
				return
			}
			totalSize, err := strconv.Atoi(fields[len(fields)-1])
			if err != nil {
				return
			}
			message := make([]byte, totalSize+2)
			if _, err := io.ReadFull(reader, message); err != nil {
				return
			}
			r.mu.Lock()
			r.publications = append(r.publications, recordedCommandPublication{subject: fields[1], payload: string(message[headerSize:totalSize])})
			r.mu.Unlock()
		}
	}
}

// published returns what was published so far, after a round trip to the
// server.
func (r *recordingCommandNATS) published(t *testing.T) []recordedCommandPublication {
	t.Helper()
	require.NoError(t, r.connection.Flush())
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.publications)
}

func TestServerCommandRecordsAuditEventBeforePublishing(t *testing.T) {
	commandCall := func(command string) serverHandlerCall {
		body, err := json.Marshal(map[string]string{"command": command})
		require.NoError(t, err)
		return serverHandlerCall{
			handler: (*HTTPNetworkScopedRequest).handleServerCommand,
			method:  http.MethodPost,
			query:   auditTestServerQuery,
			body:    string(body),
		}
	}
	newCommandRequest := func(t *testing.T, d *serverHandlerDB) (*HTTPNetworkScopedRequest, *recordingCommandNATS) {
		t.Helper()
		recorder, manager := newRecordingCommandNATS(t)
		scoped := d.request()
		scoped.natsManager = manager
		return scoped, recorder
	}

	t.Run("success", func(t *testing.T) {
		d := newServerHandlerDB(t)
		scoped, recorder := newCommandRequest(t, d)

		response := commandCall(auditTestConsoleCommand).serve(t, scoped)

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, []string{"GetServerByUniqueIdAndNetwork", "GetServerGroupByIDAndNetwork", "InsertAuditEvent"}, d.log)
		event := requireServerAuditEvent(t, d, "servers.send_command", "lobby-3")
		require.Nil(t, event.Changes, "the command is never recorded")
		encoded, err := json.Marshal(d.audits)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), "console-password-value", "no part of the command reaches the event")
		require.NotContains(t, string(encoded), "authme")
		require.Equal(t, []recordedCommandPublication{{
			subject: auditTestNetworkID + ".server." + auditTestServerID + ".command",
			payload: auditTestConsoleCommand,
		}}, recorder.published(t))
	})

	t.Run("audit failure publishes nothing", func(t *testing.T) {
		d := newServerHandlerDB(t)
		d.auditErr = errors.New("audit insert failed")
		scoped, recorder := newCommandRequest(t, d)

		response := commandCall(auditTestConsoleCommand).serve(t, scoped)

		require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
		require.Equal(t, []string{"GetServerByUniqueIdAndNetwork", "GetServerGroupByIDAndNetwork", "InsertAuditEvent"}, d.log)
		require.Empty(t, recorder.published(t), "no command may go to NATS")
	})

	for _, test := range []struct {
		name       string
		call       serverHandlerCall
		wantStatus int
	}{
		{name: "empty command", call: commandCall(""), wantStatus: http.StatusBadRequest},
		{
			name:       "invalid server ID",
			call:       serverHandlerCall{handler: (*HTTPNetworkScopedRequest).handleServerCommand, method: http.MethodPost, query: "server_id=not-a-uuid", body: `{"command": "list"}`},
			wantStatus: http.StatusBadRequest,
		},
	} {
		t.Run(test.name+" records nothing", func(t *testing.T) {
			d := newServerHandlerDB(t)
			scoped, recorder := newCommandRequest(t, d)

			response := test.call.serve(t, scoped)

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.Empty(t, recorder.published(t))
		})
	}

	t.Run("caller without execute permission records nothing", func(t *testing.T) {
		d := newServerHandlerDB(t)
		scoped, recorder := newCommandRequest(t, d)
		scoped.authResult.Claims = claimsWithPermissions(auditTestNetworkID, []auth.Permission{
			{Resource: string(auth.ResourceServers), Action: string(auth.ActionRead)},
		})

		response := commandCall("list").serve(t, scoped)

		require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		require.Empty(t, d.audits)
		require.Empty(t, recorder.published(t))
	})
}
