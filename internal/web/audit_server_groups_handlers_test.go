package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/cache"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/models"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/server"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

var sqlcQueryName = regexp.MustCompile(`-- name: (\w+) `)

// serverGroupHandlerDB fakes the queries the server group handlers run. It
// is its own transaction, so log shows every statement by its sqlc query name
// in order, together with Begin, Commit, and Rollback.
type serverGroupHandlerDB struct {
	pgx.Tx
	t *testing.T

	// group is the stored row that lookups return.
	group db.ServerGroup
	// written is the row that INSERT and UPDATE ... RETURNING return.
	written  db.ServerGroup
	usage    int64
	servers  []db.Server
	auditErr error

	log    []string
	audits []db.InsertAuditEventParams
}

func newServerGroupHandlerDB(t *testing.T) *serverGroupHandlerDB {
	t.Helper()
	group := auditTestServerGroup(t)
	return &serverGroupHandlerDB{t: t, group: group, written: group}
}

// request returns a scoped request on d for a JWT user with full permissions.
// Its plain queries reject audit inserts, which only d's transaction accepts.
func (d *serverGroupHandlerDB) request() *HTTPNetworkScopedRequest {
	d.t.Helper()
	return d.requestOn(newAuditInsertTxGuard(d.t, d))
}

// executeRequest is request for actions that record their audit event
// without a transaction, before they run.
func (d *serverGroupHandlerDB) executeRequest() *HTTPNetworkScopedRequest {
	d.t.Helper()
	return d.requestOn(d)
}

func (d *serverGroupHandlerDB) requestOn(conn auditInsertTxGuardFake) *HTTPNetworkScopedRequest {
	d.t.Helper()
	scope, err := networkscope.NewFactory(conn, nil).ForNetwork(auditTestNetworkID)
	require.NoError(d.t, err)
	claims := claimsWithPermissions(auditTestNetworkID, []auth.Permission{{Resource: string(auth.ResourceAll), Action: string(auth.ActionAll)}})
	claims.ID = "user-1"
	claims.Email = "alice@example.com"
	return &HTTPNetworkScopedRequest{
		networkID:   auditTestNetworkID,
		scope:       scope,
		queries:     scope.Queries(),
		txBeginner:  conn,
		publisher:   events.NewEventPublisher(nil, nil, nil),
		authResult:  AuthResult{UserID: "user-1", AuthMethod: "jwt", Claims: claims},
		clock:       clock.NewFixed(auditTestTime),
		idGenerator: &auditIDGenerator{id: auditTestEventID},
		requestID:   "request-1",
	}
}

func (d *serverGroupHandlerDB) Begin(context.Context) (pgx.Tx, error) {
	d.log = append(d.log, "Begin")
	return d, nil
}

func (d *serverGroupHandlerDB) Commit(context.Context) error {
	d.log = append(d.log, "Commit")
	return nil
}

func (d *serverGroupHandlerDB) Rollback(context.Context) error {
	d.log = append(d.log, "Rollback")
	return nil
}

func (d *serverGroupHandlerDB) logQuery(query string) string {
	match := sqlcQueryName.FindStringSubmatch(query)
	if match == nil {
		d.t.Errorf("query without a sqlc name: %s", query)
		return ""
	}
	d.log = append(d.log, match[1])
	return match[1]
}

func (d *serverGroupHandlerDB) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	switch name := d.logQuery(query); name {
	case "InsertAuditEvent":
		var params db.InsertAuditEventParams
		setFieldsFromArgs(d.t, &params, args)
		d.audits = append(d.audits, params)
		return pgconn.NewCommandTag("INSERT 0 1"), d.auditErr
	case "DeleteServerGroupByNetwork", "DeleteManualServerStartsForGroupByNetwork",
		"StartRollingRestart", "DeleteRollingRestart", "TransitionServerToStoppingByNetwork":
		return pgconn.NewCommandTag("UPDATE 1"), nil
	default:
		d.t.Errorf("unexpected exec %s", name)
		return pgconn.CommandTag{}, fmt.Errorf("unexpected exec %s", name)
	}
}

func (d *serverGroupHandlerDB) Query(_ context.Context, query string, _ ...any) (pgx.Rows, error) {
	switch name := d.logQuery(query); name {
	case "GetServersForServerGroupByNetwork":
		values := make([]any, len(d.servers))
		for i, server := range d.servers {
			values[i] = server
		}
		return &reflectRows{values: values}, nil
	case "GetManualServerStartsForNetworks", "GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork":
		return &reflectRows{}, nil
	default:
		d.t.Errorf("unexpected query %s", name)
		return nil, fmt.Errorf("unexpected query %s", name)
	}
}

func (d *serverGroupHandlerDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	if strings.Contains(query, "-- name: GetNetworkPasswordName ") {
		return reflectRow{err: errors.New("the tests use a JWT user")}
	}
	switch name := d.logQuery(query); name {
	case "GetServerGroupByIDAndNetwork", "GetServerGroupByIDAndNetworkForUpdate":
		return reflectRow{value: d.group}
	case "GetServerGroupByNetworkAndName":
		return reflectRow{err: pgx.ErrNoRows}
	case "CreateServerGroup", "UpdateServerGroupByNetwork", "PatchServerGroupByNetwork",
		"UpdateServerGroupPropertiesByNetwork":
		return reflectRow{value: d.written}
	case "GetServerGroupTotalUsageByNetwork":
		return reflectRow{value: d.usage}
	case "GetServerByUniqueIdAndNetwork":
		for _, server := range d.servers {
			if reflect.DeepEqual(server.ID, args[0]) {
				return reflectRow{value: server}
			}
		}
		return reflectRow{err: pgx.ErrNoRows}
	case "CreateManualServerStart":
		return reflectRow{value: db.ManualServerStart{
			ID:            pgtype.UUID{Bytes: [16]byte{9}, Valid: true},
			ServerGroupID: d.group.ID,
			Status:        models.ManualServerStartStatusPending,
		}}
	default:
		d.t.Errorf("unexpected query row %s", name)
		return reflectRow{err: fmt.Errorf("unexpected query row %s", name)}
	}
}

// setFieldsFromArgs sets target's fields from query arguments in field order,
// matching how sqlc passes a params struct.
func setFieldsFromArgs(t *testing.T, target any, args []any) {
	t.Helper()
	value := reflect.ValueOf(target).Elem()
	require.Len(t, args, value.NumField())
	for i, arg := range args {
		if arg != nil {
			value.Field(i).Set(reflect.ValueOf(arg).Convert(value.Field(i).Type()))
		}
	}
}

// reflectRow scans a struct's fields in order, or a single non-struct value.
type reflectRow struct {
	value any
	err   error
}

func (r reflectRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	value := reflect.ValueOf(r.value)
	if value.Kind() != reflect.Struct {
		if len(dest) != 1 {
			return fmt.Errorf("scan %T into %d columns", r.value, len(dest))
		}
		reflect.ValueOf(dest[0]).Elem().Set(value)
		return nil
	}
	if len(dest) != value.NumField() {
		return fmt.Errorf("scan %T with %d fields into %d columns", r.value, value.NumField(), len(dest))
	}
	for i, target := range dest {
		reflect.ValueOf(target).Elem().Set(value.Field(i))
	}
	return nil
}

// reflectRows returns each value as a reflectRow.
type reflectRows struct {
	values []any
	next   int
}

func (r *reflectRows) Close()                                       {}
func (r *reflectRows) Err() error                                   { return nil }
func (r *reflectRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *reflectRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *reflectRows) Values() ([]any, error)                       { return nil, errors.New("not implemented") }
func (r *reflectRows) RawValues() [][]byte                          { return nil }
func (r *reflectRows) Conn() *pgx.Conn                              { return nil }
func (r *reflectRows) TypeMap() *pgtype.Map                         { return nil }

func (r *reflectRows) Next() bool {
	if r.next >= len(r.values) {
		return false
	}
	r.next++
	return true
}

func (r *reflectRows) Scan(dest ...any) error {
	return reflectRow{value: r.values[r.next-1]}.Scan(dest...)
}

type serverGroupHandlerCall struct {
	handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	method  string
	query   string
	body    string
}

func (c serverGroupHandlerCall) serve(t *testing.T, s *HTTPNetworkScopedRequest) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), c.method, "/v0/server-groups?"+c.query, strings.NewReader(c.body))
	c.handler(s, recorder, request)
	return recorder
}

// requireServerGroupAuditEvent checks that exactly one event was recorded,
// by the request's caller, for action on the test group, and returns it.
func requireServerGroupAuditEvent(t *testing.T, d *serverGroupHandlerDB, action string) db.InsertAuditEventParams {
	t.Helper()
	require.Len(t, d.audits, 1)
	event := d.audits[0]
	require.Equal(t, action, event.Action)
	require.Equal(t, "server_groups", event.ResourceType)
	require.Equal(t, auditTestGroupID, event.ResourceID)
	require.Equal(t, pgtype.Text{String: "lobby", Valid: true}, event.ResourceName)
	require.Equal(t, "user", event.ActorType)
	require.Equal(t, "user-1", event.ActorID)
	require.Equal(t, "request-1", event.RequestID)
	return event
}

// requireNoSecrets checks that no redacted value reached a recorded event.
func requireNoSecrets(t *testing.T, d *serverGroupHandlerDB) {
	t.Helper()
	for _, event := range d.audits {
		encoded, err := json.Marshal(event)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), auditTestSecretProperty)
		require.NotContains(t, string(encoded), "registry-password")
	}
}

const auditTestGroupQuery = "server_group_id=" + auditTestGroupID

const auditTestCreateGroupBody = `{
	"name": "lobby", "type": "SERVER", "min_memory": 512, "max_memory": 1024, "max_players": 20, "priority": 3,
	"tags": ["hub"], "properties": {"token": "` + auditTestSecretProperty + `"},
	"deployment": {"strategy": "whitelist", "hosts": [{"name": "host-a", "priority": 1}]},
	"scaling": {"min_servers": 1, "max_servers": 2, "scaling_mode": "SERVERS", "available_slots": 10, "player_threshold": 0.8},
	"source": {"type": "image", "image": "` + auditTestSecretImage + `"},
	"active": true
}`

func TestServerGroupCreateAndDeleteRecordEveryField(t *testing.T) {
	// The stored group has no blueprint, so every other field is recorded.
	var wantFields []string
	for name := range serverGroupAuditFields {
		if name != "source.blueprint" {
			wantFields = append(wantFields, name)
		}
	}
	for _, call := range []serverGroupHandlerCall{
		{handler: (*HTTPNetworkScopedRequest).handleCreateServerGroup, method: http.MethodPost, body: auditTestCreateGroupBody},
		{handler: (*HTTPNetworkScopedRequest).handleDeleteServerGroup, method: http.MethodDelete, query: auditTestGroupQuery},
	} {
		t.Run(call.method, func(t *testing.T) {
			d := newServerGroupHandlerDB(t)

			response := call.serve(t, d.request())

			require.Less(t, response.Code, 300, response.Body.String())
			require.Len(t, d.audits, 1)
			var changes map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(d.audits[0].Changes, &changes))
			require.ElementsMatch(t, wantFields, slices.Collect(maps.Keys(changes)))
			require.NotContains(t, changes, "properties")
			require.JSONEq(t, `{"changed": true}`, string(changes["source.image"]))
			requireNoSecrets(t, d)
		})
	}
}

func TestServerGroupWriteHandlersRecordNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name       string
		call       serverGroupHandlerCall
		setup      func(*serverGroupHandlerDB)
		wantStatus int
	}{
		{
			name: "create with invalid memory",
			call: serverGroupHandlerCall{
				handler: (*HTTPNetworkScopedRequest).handleCreateServerGroup,
				method:  http.MethodPost,
				body:    strings.Replace(auditTestCreateGroupBody, `"max_memory": 1024`, `"max_memory": 0`, 1),
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "update with invalid memory",
			call: serverGroupHandlerCall{
				handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroup,
				method:  http.MethodPut,
				query:   auditTestGroupQuery,
				body:    strings.Replace(auditTestCreateGroupBody, `"max_memory": 1024`, `"max_memory": 0`, 1),
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "patch with invalid memory",
			call: serverGroupHandlerCall{
				handler: (*HTTPNetworkScopedRequest).handlePatchServerGroup,
				method:  http.MethodPatch,
				query:   auditTestGroupQuery,
				body:    `{"max_memory": 0}`,
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "delete a group in use",
			call: serverGroupHandlerCall{
				handler: (*HTTPNetworkScopedRequest).handleDeleteServerGroup,
				method:  http.MethodDelete,
				query:   auditTestGroupQuery,
			},
			setup:      func(d *serverGroupHandlerDB) { d.usage = 1 },
			wantStatus: http.StatusConflict,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newServerGroupHandlerDB(t)
			if test.setup != nil {
				test.setup(d)
			}

			response := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.NotContains(t, d.log, "Commit")
		})
	}
}

func TestServerGroupPropertyHandlersRecordNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name       string
		call       serverGroupHandlerCall
		wantStatus int
	}{
		{
			name:       "replace with a malformed body",
			call:       serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroupProperties, method: http.MethodPut, query: auditTestGroupQuery, body: `{"properties": [`},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "merge without a group ID",
			call:       serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handlePatchServerGroupProperties, method: http.MethodPatch, body: `{"properties": {}}`},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "delete without keys",
			call:       serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleDeleteServerGroupProperties, method: http.MethodDelete, query: auditTestGroupQuery, body: `{"keys": []}`},
			wantStatus: http.StatusBadRequest,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newServerGroupHandlerDB(t)

			response := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Empty(t, d.log, "rejected before touching the database")
		})
	}
}

func TestServerGroupPropertyHandlersRecordNothing(t *testing.T) {
	for _, call := range []serverGroupHandlerCall{
		{handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroupProperties, method: http.MethodPut, query: auditTestGroupQuery, body: `{"properties": {"token": "new"}}`},
		{handler: (*HTTPNetworkScopedRequest).handlePatchServerGroupProperties, method: http.MethodPatch, query: auditTestGroupQuery, body: `{"properties": {"token": "new"}}`},
		{handler: (*HTTPNetworkScopedRequest).handleDeleteServerGroupProperties, method: http.MethodDelete, query: auditTestGroupQuery, body: `{"keys": ["token"]}`},
	} {
		t.Run(call.method, func(t *testing.T) {
			d := newServerGroupHandlerDB(t)
			// Any audit insert would fail the request.
			d.auditErr = errors.New("audit insert failed")

			response := call.serve(t, d.request())

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Contains(t, d.log, "UpdateServerGroupPropertiesByNetwork")
			require.NotContains(t, d.log, "InsertAuditEvent")
		})
	}
}

// Replacing properties overwrites the whole value, so it needs no row lock and
// does not hold up servers being created for the group.
func TestServerGroupPropertiesReplaceTakesNoRowLock(t *testing.T) {
	d := newServerGroupHandlerDB(t)
	call := serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroupProperties, method: http.MethodPut, query: auditTestGroupQuery, body: `{"properties": {"token": "new"}}`}

	response := call.serve(t, d.request())

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, []string{"UpdateServerGroupPropertiesByNetwork"}, d.log)
}

const auditTestSlotsScaling = `{"min_servers":1,"max_servers":2,"scaling_mode":"SLOTS","available_slots":10,"player_threshold":0.8}`

func TestServerGroupQueueAndRollingRestartHandlersRecordAuditEvents(t *testing.T) {
	for _, test := range []struct {
		name       string
		call       serverGroupHandlerCall
		slots      bool
		wantStatus int
		wantWrite  string
		wantAction string
	}{
		{
			name:       "queue start",
			call:       serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleQueueServerGroupStart, method: http.MethodPost, body: `{"server_group_id": "` + auditTestGroupID + `"}`},
			wantStatus: http.StatusAccepted,
			wantWrite:  "CreateManualServerStart",
			wantAction: "server_groups.queue_start",
		},
		{
			name:       "clear start queue",
			call:       serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleClearServerGroupStartQueue, method: http.MethodDelete, query: auditTestGroupQuery},
			wantStatus: http.StatusOK,
			wantWrite:  "DeleteManualServerStartsForGroupByNetwork",
			wantAction: "server_groups.clear_start_queue",
		},
		{
			name:       "start rolling restart",
			call:       serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleStartRollingRestart, method: http.MethodPost, body: `{"server_group_id": "` + auditTestGroupID + `"}`},
			slots:      true,
			wantStatus: http.StatusAccepted,
			wantWrite:  "StartRollingRestart",
			wantAction: "server_groups.start_rolling_restart",
		},
		{
			name:       "cancel rolling restart",
			call:       serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleCancelRollingRestart, method: http.MethodDelete, query: "group_id=" + auditTestGroupID},
			wantStatus: http.StatusOK,
			wantWrite:  "DeleteRollingRestart",
			wantAction: "server_groups.cancel_rolling_restart",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setup := func(d *serverGroupHandlerDB) {
				if test.slots {
					d.group.ScalingConfig = []byte(auditTestSlotsScaling)
				}
			}
			wantLog := []string{"GetServerGroupByIDAndNetwork", "Begin", test.wantWrite, "InsertAuditEvent"}

			t.Run("success", func(t *testing.T) {
				d := newServerGroupHandlerDB(t)
				setup(d)

				response := test.call.serve(t, d.request())

				require.Equal(t, test.wantStatus, response.Code, response.Body.String())
				require.Equal(t, append(wantLog, "Commit"), d.log[:len(wantLog)+1])
				event := requireServerGroupAuditEvent(t, d, test.wantAction)
				require.Nil(t, event.Changes, "execute actions without parameters record no changes")
			})

			t.Run("audit failure rolls back", func(t *testing.T) {
				d := newServerGroupHandlerDB(t)
				setup(d)
				d.auditErr = errors.New("audit insert failed")

				response := test.call.serve(t, d.request())

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				require.Equal(t, append(wantLog, "Rollback"), d.log)
			})
		})
	}
}

func TestServerGroupQueueAndRollingRestartHandlersRecordNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name  string
		call  serverGroupHandlerCall
		setup func(*serverGroupHandlerDB)
	}{
		{
			name:  "queue start for an inactive group",
			call:  serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleQueueServerGroupStart, method: http.MethodPost, body: `{"server_group_id": "` + auditTestGroupID + `"}`},
			setup: func(d *serverGroupHandlerDB) { d.group.Active = false },
		},
		{
			name: "clear start queue with an invalid group ID",
			call: serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleClearServerGroupStartQueue, method: http.MethodDelete, query: "server_group_id=not-a-uuid"},
		},
		{
			name: "rolling restart without slots scaling",
			call: serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleStartRollingRestart, method: http.MethodPost, body: `{"server_group_id": "` + auditTestGroupID + `"}`},
		},
		{
			name: "cancel rolling restart without a group ID",
			call: serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleCancelRollingRestart, method: http.MethodDelete},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newServerGroupHandlerDB(t)
			if test.setup != nil {
				test.setup(d)
			}

			response := test.call.serve(t, d.request())

			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.NotContains(t, d.log, "Begin")
		})
	}
}

// recordingStopDispatcher records the servers it is asked to stop.
type recordingStopDispatcher struct {
	serverIDs []string
}

func (d *recordingStopDispatcher) DispatchStopRequests(_ context.Context, _ string, serverIDs []string) {
	d.serverIDs = append(d.serverIDs, serverIDs...)
}

func TestStopAllServersRecordsAuditEventBeforeStopping(t *testing.T) {
	const serverID = "00000000-0000-0000-0000-0000000000e1"
	call := serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleStopAllServers, method: http.MethodPost, query: auditTestGroupQuery}
	newStopAllRequest := func(t *testing.T, d *serverGroupHandlerDB) (*HTTPNetworkScopedRequest, *recordingStopDispatcher) {
		t.Helper()
		d.servers = []db.Server{{
			ID:            mustScanUUID(t, serverID),
			McNetworkID:   d.group.McNetworkID,
			ServerGroupID: d.group.ID,
			State:         "AVAILABLE",
		}}
		store := cache.NewMemoryStore(time.Minute, 20)
		t.Cleanup(func() { require.NoError(t, store.Close()) })
		dispatcher := &recordingStopDispatcher{}
		scoped := d.executeRequest()
		scoped.stopService = server.NewStopService(dispatcher, cache.NewMetadataStore(store, time.Minute), nil)
		return scoped, dispatcher
	}

	t.Run("success", func(t *testing.T) {
		d := newServerGroupHandlerDB(t)
		scoped, dispatcher := newStopAllRequest(t, d)

		response := call.serve(t, scoped)

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, []string{
			"GetServerGroupByIDAndNetwork", "GetServersForServerGroupByNetwork", "InsertAuditEvent",
			"GetServerByUniqueIdAndNetwork", "TransitionServerToStoppingByNetwork",
		}, d.log, "the event is recorded before any server stops")
		event := requireServerGroupAuditEvent(t, d, "server_groups.stop_all")
		require.Nil(t, event.Changes)
		require.Equal(t, []string{serverID}, dispatcher.serverIDs)
	})

	t.Run("audit failure stops nothing", func(t *testing.T) {
		d := newServerGroupHandlerDB(t)
		d.auditErr = errors.New("audit insert failed")
		scoped, dispatcher := newStopAllRequest(t, d)

		response := call.serve(t, scoped)

		require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
		require.Equal(t, []string{"GetServerGroupByIDAndNetwork", "GetServersForServerGroupByNetwork", "InsertAuditEvent"}, d.log)
		require.Empty(t, dispatcher.serverIDs, "no stop request may go to NATS")
	})

	t.Run("invalid group ID records nothing", func(t *testing.T) {
		d := newServerGroupHandlerDB(t)
		scoped, dispatcher := newStopAllRequest(t, d)
		invalid := call
		invalid.query = "server_group_id=not-a-uuid"

		response := invalid.serve(t, scoped)

		require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		require.Empty(t, d.log)
		require.Empty(t, dispatcher.serverIDs)
	})
}

// recordingWorkflowDispatcher records the workflow requests it is asked to
// send and reports each as succeeded.
type recordingWorkflowDispatcher struct {
	requests []server.ManualWorkflowDispatchRequest
}

func (d *recordingWorkflowDispatcher) DispatchManualWorkflowRequests(
	_ context.Context,
	_ string,
	requests []server.ManualWorkflowDispatchRequest,
) []server.ManualWorkflowDispatchOutcome {
	d.requests = append(d.requests, requests...)
	outcomes := make([]server.ManualWorkflowDispatchOutcome, len(requests))
	for i, request := range requests {
		outcomes[i] = server.ManualWorkflowDispatchOutcome{ServerID: request.ServerID, Accepted: true, Success: true}
	}
	return outcomes
}

func TestExecuteServerGroupWorkflowRecordsAuditEventBeforeDispatch(t *testing.T) {
	newWorkflowRequest := func(t *testing.T, d *serverGroupHandlerDB) (*HTTPNetworkScopedRequest, *recordingWorkflowDispatcher) {
		t.Helper()
		d.servers = []db.Server{{
			ID:            mustScanUUID(t, "00000000-0000-0000-0000-0000000000e1"),
			McNetworkID:   d.group.McNetworkID,
			ServerGroupID: d.group.ID,
			ServerhostID:  mustScanUUID(t, "00000000-0000-0000-0000-0000000000e2"),
			State:         "AVAILABLE",
		}}
		dispatcher := &recordingWorkflowDispatcher{}
		scoped := d.executeRequest()
		scoped.manualWorkflowService = server.NewManualWorkflowService(dispatcher)
		return scoped, dispatcher
	}
	workflowCall := func(workflowID string) serverGroupHandlerCall {
		return serverGroupHandlerCall{
			handler: (*HTTPNetworkScopedRequest).handleExecuteServerGroupWorkflow,
			method:  http.MethodPost,
			query:   auditTestGroupQuery,
			body:    `{"workflow_id": "` + workflowID + `"}`,
		}
	}
	lookups := []string{
		"GetServerGroupByIDAndNetwork", "GetServersForServerGroupByNetwork",
		"GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork",
		"GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork",
	}

	t.Run("success", func(t *testing.T) {
		d := newServerGroupHandlerDB(t)
		scoped, dispatcher := newWorkflowRequest(t, d)

		response := workflowCall(" backup ").serve(t, scoped)

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, append(slices.Clone(lookups), "InsertAuditEvent"), d.log)
		event := requireServerGroupAuditEvent(t, d, "server_groups.run_workflow")
		require.JSONEq(t, `{"workflow_id": {"from": null, "to": "backup"}}`, string(event.Changes))
		require.Len(t, dispatcher.requests, 1)
	})

	t.Run("audit failure dispatches nothing", func(t *testing.T) {
		d := newServerGroupHandlerDB(t)
		d.auditErr = errors.New("audit insert failed")
		scoped, dispatcher := newWorkflowRequest(t, d)
		call := workflowCall("backup")

		requireAuditFailureReported(t, scoped, auditHandlerCall{
			handler: call.handler, method: call.method, path: "/v0/server-groups?" + call.query, body: call.body,
		})

		require.Equal(t, append(slices.Clone(lookups), "InsertAuditEvent"), d.log)
		require.Empty(t, dispatcher.requests, "no workflow request may go to NATS")
	})

	for _, test := range []struct {
		name       string
		workflowID string
	}{
		{name: "missing workflow ID", workflowID: " "},
		{name: "workflow not configured for manual runs", workflowID: "deploy"},
	} {
		t.Run(test.name+" records nothing", func(t *testing.T) {
			d := newServerGroupHandlerDB(t)
			scoped, dispatcher := newWorkflowRequest(t, d)

			response := workflowCall(test.workflowID).serve(t, scoped)

			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.Empty(t, dispatcher.requests)
		})
	}
}

func TestServerGroupWritesRepairCorruptRowsAndStillRecord(t *testing.T) {
	scaling := `"scaling": {"min_servers": 1, "max_servers": 2, "scaling_mode": "SERVERS", "available_slots": 10, "player_threshold": 0.8}`
	for _, test := range []struct {
		name        string
		call        serverGroupHandlerCall
		wantAction  string
		wantChanges func(*testing.T, string)
	}{
		{
			name:       "replace the group",
			call:       serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroup, method: http.MethodPut, query: auditTestGroupQuery, body: auditTestCreateGroupBody},
			wantAction: "server_groups.update",
			wantChanges: func(t *testing.T, changes string) {
				require.Contains(t, changes, `"max_players":{"from":null,"to":20}`, "unreadable before values record the new values from null")
			},
		},
		{
			name:       "patch the corrupt config",
			call:       serverGroupHandlerCall{handler: (*HTTPNetworkScopedRequest).handlePatchServerGroup, method: http.MethodPatch, query: auditTestGroupQuery, body: `{` + scaling + `}`},
			wantAction: "server_groups.update",
			wantChanges: func(t *testing.T, changes string) {
				require.Contains(t, changes, `"scaling.max_servers":{"from":null,"to":2}`)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newServerGroupHandlerDB(t)
			d.group = corruptServerGroup(t)
			wide := wideevent.NewHTTPEvent(test.call.method, "/v0/server-groups")
			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(wideevent.WithEvent(t.Context(), wide),
				test.call.method, "/v0/server-groups?"+test.call.query, strings.NewReader(test.call.body))

			test.call.handler(d.request(), recorder, request)

			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			require.Contains(t, d.log, "Commit")
			event := requireServerGroupAuditEvent(t, d, test.wantAction)
			test.wantChanges(t, string(event.Changes))
			requireNoSecrets(t, d)
			var noted []string
			for _, field := range wide.ToFields() {
				if field.Key == "audit_values_unreadable" {
					noted = append(noted, field.String)
				}
			}
			require.Len(t, noted, 1, "the wide event notes the unreadable before values")
			require.Contains(t, noted[0], "audit before values are unreadable")
			require.NotContains(t, noted[0], auditTestSecretProperty, "the note never holds the stored JSON")
		})
	}
}
