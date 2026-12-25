package web

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/server"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// requirePersistentServerAuditEvent checks that exactly one event was
// recorded, by the request's caller, for action on the test persistent
// server, and returns it.
func requirePersistentServerAuditEvent(t *testing.T, d *persistentServerHandlerDB, action string) db.InsertAuditEventParams {
	t.Helper()
	require.Len(t, d.audits, 1)
	event := d.audits[0]
	require.Equal(t, action, event.Action)
	require.Equal(t, "persistent_servers", event.ResourceType)
	require.Equal(t, persistentTestServerID, event.ResourceID)
	require.Equal(t, pgtype.Text{String: "survival", Valid: true}, event.ResourceName)
	require.Equal(t, "user", event.ActorType)
	require.Equal(t, "user-1", event.ActorID)
	require.Equal(t, "request-1", event.RequestID)
	return event
}

// requireNoPersistentServerSecrets checks that no redacted value reached a
// recorded event.
func requireNoPersistentServerSecrets(t *testing.T, d *persistentServerHandlerDB) {
	t.Helper()
	for _, event := range d.audits {
		encoded, err := json.Marshal(event)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), auditTestSecretProperty)
		require.NotContains(t, string(encoded), "registry-password")
		require.NotContains(t, string(encoded), persistentTestOverflowLiteral)
	}
}

const persistentTestWriteBody = `{
	"name": "survival", "type": "SERVER", "min_memory": 512, "max_memory": 1024, "max_players": 20, "priority": 3,
	"tags": ["main"], "properties": {"token": "` + auditTestSecretProperty + `"},
	"serverhost_id": "` + persistentTestServerhostID + `",
	"workflows": {"when": {"start": ["prepare"], "stop": []}, "manual": ["backup"]},
	"source": {"type": "image", "image": "` + auditTestSecretImage + `"},
	"active": true
}`

func persistentTestWriteCalls() map[string]persistentServerHandlerCall {
	return map[string]persistentServerHandlerCall{
		"create": {handler: (*HTTPNetworkScopedRequest).handleCreatePersistentServer, method: http.MethodPost, body: persistentTestWriteBody},
		"update": {handler: (*HTTPNetworkScopedRequest).handleUpdatePersistentServer, method: http.MethodPut, query: persistentTestQuery,
			body: strings.Replace(persistentTestWriteBody, `"max_players": 20`, `"max_players": 40`, 1)},
		"patch":  {handler: (*HTTPNetworkScopedRequest).handlePatchPersistentServer, method: http.MethodPatch, query: persistentTestQuery, body: `{"max_players": 40}`},
		"delete": {handler: (*HTTPNetworkScopedRequest).handleDeletePersistentServer, method: http.MethodDelete, query: persistentTestQuery},
	}
}

func TestPersistentServerUnchangedUpdateRecordsNothing(t *testing.T) {
	d := newPersistentServerHandlerDB(t)

	response := persistentTestWriteCalls()["patch"].serve(t, d.request())

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Empty(t, d.audits)
}

func TestPersistentServerCreateAndDeleteRecordEveryField(t *testing.T) {
	// The stored server has no blueprint, so every other field is recorded.
	wantFields := slices.DeleteFunc(slices.Collect(maps.Keys(persistentServerAuditFields)),
		func(name string) bool { return name == "source.blueprint" })
	calls := persistentTestWriteCalls()
	for _, name := range []string{"create", "delete"} {
		t.Run(name, func(t *testing.T) {
			d := newPersistentServerHandlerDB(t)

			response := calls[name].serve(t, d.request())

			require.Less(t, response.Code, 300, response.Body.String())
			require.Len(t, d.audits, 1)
			requirePersistentAuditChangedFields(t, d.audits[0].Changes, wantFields)
			var changes map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(d.audits[0].Changes, &changes))
			require.NotContains(t, changes, "properties")
			require.JSONEq(t, `{"changed": true}`, string(changes["source.image"]))
			requireNoPersistentServerSecrets(t, d)
		})
	}
}

func TestPersistentServerWriteHandlersRecordNothingOnRejection(t *testing.T) {
	calls := persistentTestWriteCalls()
	invalidMemory := func(call persistentServerHandlerCall) persistentServerHandlerCall {
		call.body = strings.Replace(call.body, `"max_memory": 1024`, `"max_memory": 0`, 1)
		return call
	}
	for _, test := range []struct {
		name       string
		call       persistentServerHandlerCall
		setup      func(*persistentServerHandlerDB)
		wantStatus int
	}{
		{name: "create with invalid memory", call: invalidMemory(calls["create"]), wantStatus: http.StatusBadRequest},
		{name: "update with invalid memory", call: invalidMemory(calls["update"]), wantStatus: http.StatusBadRequest},
		{
			name:       "patch with invalid memory",
			call:       persistentServerHandlerCall{handler: calls["patch"].handler, method: http.MethodPatch, query: persistentTestQuery, body: `{"max_memory": 0}`},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "delete a missing server",
			call:       calls["delete"],
			setup:      func(d *persistentServerHandlerDB) { d.deletedServerRows = 0 },
			wantStatus: http.StatusNotFound,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newPersistentServerHandlerDB(t)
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

// servePersistentServerWithWideEvent serves call with a wide event and returns the values
// noted under audit_values_unreadable.
func servePersistentServerWithWideEvent(t *testing.T, s *HTTPNetworkScopedRequest, call persistentServerHandlerCall) (*httptest.ResponseRecorder, []string) {
	t.Helper()
	wide := wideevent.NewHTTPEvent(call.method, "/v0/persistent-servers")
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(wideevent.WithEvent(t.Context(), wide),
		call.method, "/v0/persistent-servers?"+call.query, strings.NewReader(call.body))
	call.handler(s, recorder, request)
	var noted []string
	for _, field := range wide.ToFields() {
		if field.Key == "audit_values_unreadable" {
			noted = append(noted, field.String)
		}
	}
	return recorder, noted
}

func TestPersistentServerWritesRepairCorruptRowsAndStillRecord(t *testing.T) {
	calls := persistentTestWriteCalls()
	for _, test := range []struct {
		name        string
		call        persistentServerHandlerCall
		wantStatus  int
		wantChanges func(*testing.T, string)
	}{
		{
			name:       "replace the server",
			call:       calls["update"],
			wantStatus: http.StatusOK,
			wantChanges: func(t *testing.T, changes string) {
				require.Contains(t, changes, `"max_players":{"from":null,"to":20}`, "unreadable before values record the new values from null")
			},
		},
		{
			name: "patch the corrupt workflows",
			call: persistentServerHandlerCall{handler: calls["patch"].handler, method: http.MethodPatch, query: persistentTestQuery,
				body: `{"workflows": {"when": {"start": [], "stop": []}, "manual": []}}`},
			wantStatus: http.StatusOK,
			wantChanges: func(t *testing.T, changes string) {
				require.Contains(t, changes, `"workflows.manual":{"from":null,"to":["backup"]}`)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newPersistentServerHandlerDB(t)
			d.server = corruptPersistentServer(t)
			d.locked = corruptPersistentServer(t)

			response, noted := servePersistentServerWithWideEvent(t, d.request(), test.call)

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Contains(t, d.log, "Commit")
			require.Len(t, d.audits, 1)
			event := requirePersistentServerAuditEvent(t, d, d.audits[0].Action)
			test.wantChanges(t, string(event.Changes))
			requireNoPersistentServerSecrets(t, d)
			require.Len(t, noted, 1, "the wide event notes the unreadable before values")
			require.Contains(t, noted[0], "audit before values are unreadable")
			require.NotContains(t, noted[0], auditTestSecretProperty, "the note never holds the stored JSON")
			require.NotContains(t, noted[0], persistentTestOverflowLiteral, "the note never quotes a stored number")
		})
	}
}

func persistentTestPropertyCalls() map[string]persistentServerHandlerCall {
	return map[string]persistentServerHandlerCall{
		"replace": {handler: (*HTTPNetworkScopedRequest).handleUpdatePersistentServerProperties, method: http.MethodPut, query: persistentTestQuery, body: `{"properties": {"token": "new"}}`},
		"merge":   {handler: (*HTTPNetworkScopedRequest).handlePatchPersistentServerProperties, method: http.MethodPatch, query: persistentTestQuery, body: `{"properties": {"token": "new"}}`},
		"delete":  {handler: (*HTTPNetworkScopedRequest).handleDeletePersistentServerProperties, method: http.MethodDelete, query: persistentTestQuery, body: `{"keys": ["token"]}`},
	}
}

func TestPersistentServerPropertyHandlersRecordNothingOnRejection(t *testing.T) {
	calls := persistentTestPropertyCalls()
	for _, test := range []struct {
		name string
		call persistentServerHandlerCall
	}{
		{name: "replace with a malformed body", call: persistentServerHandlerCall{handler: calls["replace"].handler, method: http.MethodPut, query: persistentTestQuery, body: `{"properties": [`}},
		{name: "merge without a server ID", call: persistentServerHandlerCall{handler: calls["merge"].handler, method: http.MethodPatch, body: `{"properties": {}}`}},
		{name: "delete without keys", call: persistentServerHandlerCall{handler: calls["delete"].handler, method: http.MethodDelete, query: persistentTestQuery, body: `{"keys": []}`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newPersistentServerHandlerDB(t)

			response := test.call.serve(t, d.request())

			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.Empty(t, d.log, "rejected before touching the database")
		})
	}

	t.Run("merge into properties that are not an object", func(t *testing.T) {
		d := newPersistentServerHandlerDB(t)
		d.locked.Properties = []byte(`["not an object"]`)

		response := calls["merge"].serve(t, d.request())

		require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		require.Empty(t, d.audits)
		require.NotContains(t, d.log, "Commit")
	})
}

func TestPersistentServerPropertyHandlersRecordNothing(t *testing.T) {
	for name, call := range persistentTestPropertyCalls() {
		t.Run(name, func(t *testing.T) {
			d := newPersistentServerHandlerDB(t)

			response := call.serve(t, d.request())

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Contains(t, d.log, "Commit")
			require.NotContains(t, d.log, "InsertAuditEvent")
			require.Empty(t, d.audits)
		})
	}
}

func TestPersistentServerPropertiesReplaceRepairsUnreadableProperties(t *testing.T) {
	d := newPersistentServerHandlerDB(t)
	d.locked.Properties = []byte(`[` + persistentTestOverflowLiteral + `]`)
	call := persistentTestPropertyCalls()["replace"]
	call.body = `{"properties": {}}`

	response := call.serve(t, d.request())

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, d.log, "Commit")
	require.Len(t, d.storedProperties, 1)
	require.JSONEq(t, `{}`, string(d.storedProperties[0]), "the write repaired the properties")
	require.Empty(t, d.audits)
}

func TestExecutePersistentServerWorkflowRecordsAuditEventBeforeDispatch(t *testing.T) {
	newWorkflowRequest := func(t *testing.T, d *persistentServerHandlerDB) (*HTTPNetworkScopedRequest, *recordingWorkflowDispatcher) {
		t.Helper()
		d.instances = []db.ListServersWithFiltersRow{{
			ID:                 mustScanUUID(t, "00000000-0000-0000-0000-0000000000f3"),
			McNetworkID:        d.server.McNetworkID,
			PersistentServerID: d.server.ID,
			ServerhostID:       d.server.ServerhostID,
			State:              "AVAILABLE",
		}}
		dispatcher := &recordingWorkflowDispatcher{}
		scoped := d.request()
		scoped.manualWorkflowService = server.NewManualWorkflowService(dispatcher)
		return scoped, dispatcher
	}
	workflowCall := func(workflowID string) persistentServerHandlerCall {
		return persistentServerHandlerCall{
			handler: (*HTTPNetworkScopedRequest).handleExecutePersistentServerWorkflow,
			method:  http.MethodPost,
			query:   persistentTestQuery,
			body:    `{"workflow_id": "` + workflowID + `"}`,
		}
	}
	lookups := []string{
		"GetPersistentServerByUniqueIdAndNetwork", "ListServersWithFilters",
		"GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetwork",
		"GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetwork",
	}

	t.Run("success", func(t *testing.T) {
		d := newPersistentServerHandlerDB(t)
		scoped, dispatcher := newWorkflowRequest(t, d)

		response := workflowCall(" backup ").serve(t, scoped)

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, append(slices.Clone(lookups), "InsertAuditEvent"), d.log)
		event := requirePersistentServerAuditEvent(t, d, "persistent_servers.run_workflow")
		require.JSONEq(t, `{"workflow_id": {"from": null, "to": "backup"}}`, string(event.Changes))
		require.Len(t, dispatcher.requests, 1)
	})

	t.Run("audit failure dispatches nothing", func(t *testing.T) {
		d := newPersistentServerHandlerDB(t)
		d.auditErr = errors.New("audit insert failed")
		scoped, dispatcher := newWorkflowRequest(t, d)
		call := workflowCall("backup")

		requireAuditFailureReported(t, scoped, auditHandlerCall{
			handler: call.handler, method: call.method, path: "/v0/persistent-servers?" + call.query, body: call.body,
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
			d := newPersistentServerHandlerDB(t)
			scoped, dispatcher := newWorkflowRequest(t, d)

			response := workflowCall(test.workflowID).serve(t, scoped)

			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.Empty(t, dispatcher.requests)
		})
	}
}
