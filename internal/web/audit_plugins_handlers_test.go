package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// requireAudits checks that d recorded exactly one event per want, in order,
// by the request's caller, and returns them.
func requireAudits(t *testing.T, d *scriptedHandlerDB, want ...wantAudit) []db.InsertAuditEventParams {
	t.Helper()
	require.Len(t, d.audits, len(want))
	for i, w := range want {
		event := d.audits[i]
		require.Equal(t, w.action, event.Action, "event %d", i)
		require.Equal(t, w.resourceType, event.ResourceType, "event %d", i)
		require.Equal(t, w.resourceID, event.ResourceID, "event %d", i)
		require.Equal(t, pgtype.Text{String: w.resourceName, Valid: w.resourceName != ""}, event.ResourceName, "event %d", i)
		require.Equal(t, "user", event.ActorType)
		require.Equal(t, "user-1", event.ActorID)
		require.Equal(t, "request-1", event.RequestID)
		if w.changes != "" {
			require.JSONEq(t, w.changes, string(event.Changes), "event %d", i)
		}
	}
	return d.audits
}

type wantAudit struct {
	action       string
	resourceType string
	resourceID   string
	resourceName string
	// changes is the expected JSON, or empty to skip the check.
	changes string
}

// requireNoAuditSecrets checks that none of secrets reached a recorded event.
func requireNoAuditSecrets(t *testing.T, d *scriptedHandlerDB, secrets ...string) {
	t.Helper()
	for _, event := range d.audits {
		encoded, err := json.Marshal(event)
		require.NoError(t, err)
		for _, secret := range secrets {
			require.NotContains(t, string(encoded), secret)
		}
	}
}

// requireRolledBackAfterAudit checks that the failed audit insert was the
// last statement and rolled the transaction back.
func requireRolledBackAfterAudit(t *testing.T, d *scriptedHandlerDB) {
	t.Helper()
	require.GreaterOrEqual(t, len(d.log), 2)
	require.Contains(t, []string{"InsertAuditEvent", "InsertAuditEvents"}, d.log[len(d.log)-2])
	require.Equal(t, "Rollback", d.log[len(d.log)-1], "the failed insert must roll back the write it describes")
	require.NotContains(t, d.log, "Commit")
}

var errAuditInsert = errors.New("audit insert failed")

const pluginTestQuery = "plugin_id=" + pluginTestPluginID

const pluginTestBody = `{"name": "LuckPerms", "source_type": "URL", "source_value": "` + auditTestSecretPluginSource + `"}`

// newPluginHandlerDB returns a fake that stores the test plugin.
func newPluginHandlerDB(t *testing.T) *scriptedHandlerDB {
	t.Helper()
	d := newScriptedHandlerDB(t)
	plugin := auditTestPlugin(t)
	d.rows["GetPluginByIDAndNetwork"] = plugin
	d.rows["GetPluginByIDAndNetworkForUpdate"] = plugin
	d.rows["CreatePlugin"] = plugin
	// The update call renames the plugin.
	renamed := plugin
	renamed.Name = "LuckPerms-Legacy"
	d.rows["UpdatePluginByNetwork"] = renamed
	return d
}

var (
	createPluginCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleCreatePlugin, method: http.MethodPost, path: "/v0/plugins", body: pluginTestBody}
	updatePluginCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleUpdatePlugin, method: http.MethodPut, path: "/v0/plugins", query: pluginTestQuery,
		body: strings.Replace(pluginTestBody, `"LuckPerms"`, `"LuckPerms-Legacy"`, 1)}
	deletePluginCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleDeletePlugin, method: http.MethodDelete, path: "/v0/plugins", query: pluginTestQuery}
)

func TestPluginWriteHandlersRecordNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name       string
		call       scriptedHandlerCall
		setup      func(*scriptedHandlerDB)
		wantStatus int
	}{
		{name: "create without a name", call: scriptedHandlerCall{handler: createPluginCall.handler, method: http.MethodPost, path: "/v0/plugins",
			body: `{"source_type": "URL", "source_value": "x"}`}, wantStatus: http.StatusBadRequest},
		{name: "create a duplicate", call: createPluginCall, setup: func(d *scriptedHandlerDB) { d.rows["CreatePlugin"] = uniqueViolation() },
			wantStatus: http.StatusConflict},
		{name: "update with an invalid source type", call: scriptedHandlerCall{handler: updatePluginCall.handler, method: http.MethodPut, path: "/v0/plugins",
			query: pluginTestQuery, body: `{"name": "LuckPerms", "source_type": "FTP", "source_value": "x"}`}, wantStatus: http.StatusBadRequest},
		{name: "delete a missing plugin", call: deletePluginCall, setup: func(d *scriptedHandlerDB) { d.rows["GetPluginByIDAndNetwork"] = pgx.ErrNoRows },
			wantStatus: http.StatusNotFound},
		{name: "delete a plugin deleted concurrently", call: deletePluginCall,
			setup:      func(d *scriptedHandlerDB) { d.rows["GetPluginByIDAndNetworkForUpdate"] = pgx.ErrNoRows },
			wantStatus: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newPluginHandlerDB(t)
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

const pluginCollectionTestQuery = "plugin_collection_id=" + pluginTestCollectionID

// newPluginCollectionHandlerDB returns a fake that stores the test collection.
func newPluginCollectionHandlerDB(t *testing.T) *scriptedHandlerDB {
	t.Helper()
	d := newScriptedHandlerDB(t)
	collection := auditTestPluginCollection(t)
	d.rows["GetPluginCollectionByIDAndNetwork"] = collection
	d.rows["GetPluginCollectionByIDAndNetworkForUpdate"] = collection
	d.rows["CreatePluginCollection"] = collection
	renamed := collection
	renamed.Name = "basics"
	d.rows["UpdatePluginCollectionByNetwork"] = renamed
	return d
}

var (
	createPluginCollectionCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleCreatePluginCollection, method: http.MethodPost,
		path: "/v0/plugin-collections", body: `{"name": "essentials"}`}
	updatePluginCollectionCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleUpdatePluginCollection, method: http.MethodPut,
		path: "/v0/plugin-collections", query: pluginCollectionTestQuery, body: `{"name": "basics"}`}
	deletePluginCollectionCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleDeletePluginCollection, method: http.MethodDelete,
		path: "/v0/plugin-collections", query: pluginCollectionTestQuery}
)

func TestPluginCollectionWriteHandlersRecordAuditEvents(t *testing.T) {
	for _, test := range []struct {
		name       string
		call       scriptedHandlerCall
		wantStatus int
		wantLog    []string
		want       wantAudit
	}{
		{
			name: "create", call: createPluginCollectionCall, wantStatus: http.StatusCreated,
			wantLog: []string{"Begin", "CreatePluginCollection", "InsertAuditEvent", "Commit"},
			want: wantAudit{action: "plugins.create_collection", resourceType: "plugins", resourceID: pluginTestCollectionID, resourceName: "essentials",
				changes: `{"name": {"from": null, "to": "essentials"}}`},
		},
		{
			name: "update", call: updatePluginCollectionCall, wantStatus: http.StatusOK,
			wantLog: []string{
				"GetPluginCollectionByIDAndNetwork",
				"Begin", "GetPluginCollectionByIDAndNetworkForUpdate", "UpdatePluginCollectionByNetwork", "InsertAuditEvent", "Commit",
			},
			want: wantAudit{action: "plugins.update_collection", resourceType: "plugins", resourceID: pluginTestCollectionID, resourceName: "basics",
				changes: `{"name": {"from": "essentials", "to": "basics"}}`},
		},
		{
			name: "delete", call: deletePluginCollectionCall, wantStatus: http.StatusOK,
			wantLog: []string{
				"GetPluginCollectionByIDAndNetwork",
				"Begin", "GetPluginCollectionByIDAndNetworkForUpdate", "DeletePluginCollectionByNetwork", "InsertAuditEvent", "Commit",
			},
			want: wantAudit{action: "plugins.delete_collection", resourceType: "plugins", resourceID: pluginTestCollectionID, resourceName: "essentials",
				changes: `{"name": {"from": "essentials", "to": null}}`},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newPluginCollectionHandlerDB(t)

			response := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Equal(t, test.wantLog, d.log)
			requireAudits(t, d, test.want)
		})
	}
}

func TestPluginCollectionWriteHandlersRecordNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name       string
		call       scriptedHandlerCall
		setup      func(*scriptedHandlerDB)
		wantStatus int
	}{
		{name: "create without a name", call: scriptedHandlerCall{handler: createPluginCollectionCall.handler, method: http.MethodPost,
			path: "/v0/plugin-collections", body: `{"name": ""}`}, wantStatus: http.StatusBadRequest},
		{name: "rename to a taken name", call: updatePluginCollectionCall,
			setup: func(d *scriptedHandlerDB) { d.rows["UpdatePluginCollectionByNetwork"] = uniqueViolation() }, wantStatus: http.StatusConflict},
		{name: "delete a collection deleted concurrently", call: deletePluginCollectionCall,
			setup:      func(d *scriptedHandlerDB) { d.rows["GetPluginCollectionByIDAndNetworkForUpdate"] = pgx.ErrNoRows },
			wantStatus: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newPluginCollectionHandlerDB(t)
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

// newCollectionMemberHandlerDB returns a fake that stores the test
// collection, plugin, and membership.
func newCollectionMemberHandlerDB(t *testing.T) *scriptedHandlerDB {
	t.Helper()
	d := newScriptedHandlerDB(t)
	collection := auditTestPluginCollection(t)
	plugin := auditTestPlugin(t)
	member := auditTestCollectionMember(t)
	d.rows["GetPluginCollectionByIDAndNetwork"] = collection
	d.rows["GetPluginByIDAndNetwork"] = plugin
	d.rows["GetPluginByDetails"] = pgx.ErrNoRows
	d.rows["CreatePlugin"] = plugin
	d.rows["CreatePluginCollectionPlugin"] = member
	d.rows["GetPluginCollectionPluginByIDAndNetworkForUpdate"] = member
	return d
}

var (
	addCollectionPluginByIDCall = scriptedHandlerCall{
		handler: (*HTTPNetworkScopedRequest).handleCreatePluginCollectionPlugin, method: http.MethodPost, path: "/v0/plugin-collection-plugins",
		body: `{"plugin_collection_id": "` + pluginTestCollectionID + `", "plugin_id": "` + pluginTestPluginID + `", "version": "5.4", "required": true}`,
	}
	removeCollectionPluginCall = scriptedHandlerCall{
		handler: (*HTTPNetworkScopedRequest).handleDeletePluginCollectionPlugin, method: http.MethodDelete, path: "/v0/plugin-collection-plugins",
		query: "plugin_collection_plugin_id=" + pluginTestMemberID,
	}
)

const collectionMemberAddedChanges = `{
	"plugin_collection_plugin_id": {"from": null, "to": "` + pluginTestMemberID + `"},
	"plugin_id": {"from": null, "to": "` + pluginTestPluginID + `"},
	"plugin_name": {"from": null, "to": "LuckPerms"},
	"version": {"from": null, "to": "5.4"},
	"required": {"from": null, "to": true}
}`

func TestCollectionMembershipHandlersRecordAuditEvents(t *testing.T) {
	collectionEvent := func(action, changes string) wantAudit {
		return wantAudit{action: action, resourceType: "plugins", resourceID: pluginTestCollectionID, resourceName: "essentials", changes: changes}
	}
	for _, test := range []struct {
		name       string
		call       scriptedHandlerCall
		wantStatus int
		wantLog    []string
		want       []wantAudit
	}{
		{
			name: "add an existing plugin", call: addCollectionPluginByIDCall, wantStatus: http.StatusCreated,
			wantLog: []string{
				"GetPluginCollectionByIDAndNetwork",
				"Begin", "GetPluginByIDAndNetwork", "CreatePluginCollectionPlugin", "InsertAuditEvent", "Commit",
			},
			want: []wantAudit{collectionEvent("plugins.add_collection_plugin", collectionMemberAddedChanges)},
		},
		{
			name: "add a new plugin", call: addCollectionPluginByDetailsCall, wantStatus: http.StatusCreated,
			wantLog: []string{
				"GetPluginCollectionByIDAndNetwork",
				"Begin", "GetPluginByDetails", "CreatePlugin", "CreatePluginCollectionPlugin", "InsertAuditEvent", "InsertAuditEvent", "Commit",
			},
			want: []wantAudit{
				{action: "plugins.create", resourceType: "plugins", resourceID: pluginTestPluginID, resourceName: "LuckPerms"},
				collectionEvent("plugins.add_collection_plugin", collectionMemberAddedChanges),
			},
		},
		{
			name: "remove", call: removeCollectionPluginCall, wantStatus: http.StatusOK,
			wantLog: []string{
				"Begin", "GetPluginCollectionPluginByIDAndNetworkForUpdate", "GetPluginCollectionByIDAndNetwork", "GetPluginByIDAndNetwork",
				"DeletePluginCollectionPluginByNetwork", "InsertAuditEvent", "Commit",
			},
			want: []wantAudit{collectionEvent("plugins.remove_collection_plugin", `{
				"plugin_collection_plugin_id": {"from": "`+pluginTestMemberID+`", "to": null},
				"plugin_id": {"from": "`+pluginTestPluginID+`", "to": null},
				"plugin_name": {"from": "LuckPerms", "to": null},
				"version": {"from": "5.4", "to": null},
				"required": {"from": true, "to": null}
			}`)},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newCollectionMemberHandlerDB(t)

			response := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Equal(t, test.wantLog, d.log)
			requireAudits(t, d, test.want...)
			requireNoAuditSecrets(t, d, "plugin-source-token")
		})
	}
}

func TestCollectionMembershipHandlersRecordNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name       string
		call       scriptedHandlerCall
		setup      func(*scriptedHandlerDB)
		wantStatus int
	}{
		{name: "add without a plugin reference", call: scriptedHandlerCall{handler: addCollectionPluginByIDCall.handler, method: http.MethodPost,
			path: "/v0/plugin-collection-plugins", body: `{"plugin_collection_id": "` + pluginTestCollectionID + `"}`}, wantStatus: http.StatusBadRequest},
		{name: "add a plugin twice", call: addCollectionPluginByIDCall,
			setup: func(d *scriptedHandlerDB) { d.rows["CreatePluginCollectionPlugin"] = uniqueViolation() }, wantStatus: http.StatusConflict},
		{name: "remove a missing membership", call: removeCollectionPluginCall,
			setup:      func(d *scriptedHandlerDB) { d.rows["GetPluginCollectionPluginByIDAndNetworkForUpdate"] = pgx.ErrNoRows },
			wantStatus: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newCollectionMemberHandlerDB(t)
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

func TestCollectionMembershipHandlersRollBackWhenAuditFails(t *testing.T) {
	for _, test := range []struct {
		name string
		call scriptedHandlerCall
	}{
		{name: "add", call: addCollectionPluginByIDCall},
		{name: "add a new plugin", call: addCollectionPluginByDetailsCall},
		{name: "remove", call: removeCollectionPluginCall},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newCollectionMemberHandlerDB(t)
			d.failAuditInserts()

			response := test.call.serve(t, d.request())

			require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
			requireRolledBackAfterAudit(t, d)
		})
	}
}

// newPluginAssignmentHandlerDB returns a fake that stores the test group,
// plugin, and an assignment of the plugin to the group.
func newPluginAssignmentHandlerDB(t *testing.T) *scriptedHandlerDB {
	t.Helper()
	d := newScriptedHandlerDB(t)
	assignment := auditTestPluginAssignment(t)
	plugin := auditTestPlugin(t)
	d.rows["GetServerGroupByIDAndNetwork"] = auditTestServerGroup(t)
	d.rows["GetPluginByIDAndNetwork"] = plugin
	d.rows["GetPluginByDetails"] = pgx.ErrNoRows
	d.rows["CreatePlugin"] = plugin
	d.rows["CreatePluginAssignment"] = assignment
	d.rows["GetPluginAssignmentByIDAndNetwork"] = func(args []any) any {
		switch args[0].(pgtype.UUID).String() {
		case pluginTestAssignmentID:
			return assignment
		case pluginTestAssignmentTwoID:
			second := assignment
			second.ID = mustScanUUID(t, pluginTestAssignmentTwoID)
			second.ServerGroupID = mustScanUUID(t, pluginTestSecondGroupID)
			return second
		default:
			return pgx.ErrNoRows
		}
	}
	d.rows["GetPluginAssignmentByIDAndNetworkForUpdate"] = assignment
	updated := assignment
	updated.Version = pgtype.Text{String: "5.5", Valid: true}
	d.rows["UpdatePluginAssignmentByNetwork"] = updated
	d.lists["CreatePluginAssignmentIfNotExists"] = func(args []any) []any {
		// The second group already has the plugin.
		if args[2].(pgtype.UUID).String() == pluginTestSecondGroupID {
			return nil
		}
		return []any{assignment}
	}
	d.lists["BulkDeletePluginAssignmentsByNetwork"] = func([]any) []any {
		second := assignment
		second.ID = mustScanUUID(t, pluginTestAssignmentTwoID)
		second.ServerGroupID = mustScanUUID(t, pluginTestSecondGroupID)
		return []any{assignment, second}
	}
	return d
}

const pluginAssignmentTestQuery = "assignment_id=" + pluginTestAssignmentID

var (
	createPluginAssignmentCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleCreatePluginAssignment, method: http.MethodPost,
		path: "/v0/plugin-assignments",
		body: `{"plugin_id": "` + pluginTestPluginID + `", "server_group_id": "` + auditTestGroupID + `", "version": "5.4", "required": true}`}
	createPluginAssignmentByDetailsCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleCreatePluginAssignment, method: http.MethodPost,
		path: "/v0/plugin-assignments",
		body: `{"plugin_name": "LuckPerms", "source_type": "URL", "source_value": "` + auditTestSecretPluginSource + `",
			"server_group_id": "` + auditTestGroupID + `", "version": "5.4", "required": true}`}
	updatePluginAssignmentCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleUpdatePluginAssignment, method: http.MethodPut,
		path: "/v0/plugin-assignments", query: pluginAssignmentTestQuery,
		body: `{"plugin_id": "` + pluginTestPluginID + `", "version": "5.5", "required": true}`}
	updatePluginAssignmentByDetailsCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleUpdatePluginAssignment, method: http.MethodPut,
		path: "/v0/plugin-assignments", query: pluginAssignmentTestQuery,
		body: `{"plugin_name": "LuckPerms", "source_type": "URL", "source_value": "` + auditTestSecretPluginSource + `", "version": "5.5", "required": true}`}
	deletePluginAssignmentCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleDeletePluginAssignment, method: http.MethodDelete,
		path: "/v0/plugin-assignments", query: pluginAssignmentTestQuery}
	bulkCreatePluginAssignmentsCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleBulkCreatePluginAssignments, method: http.MethodPost,
		path: "/v0/plugin-assignments/bulk-create",
		body: `{"plugins": [{"plugin_id": "` + pluginTestPluginID + `", "version": "5.4", "required": true}],
			"server_group_ids": ["` + auditTestGroupID + `", "` + pluginTestSecondGroupID + `"]}`}
	bulkDeletePluginAssignmentsCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleBulkDeletePluginAssignments, method: http.MethodPost,
		path: "/v0/plugin-assignments/bulk-delete",
		body: `{"assignment_ids": ["` + pluginTestAssignmentID + `", "` + pluginTestAssignmentTwoID + `", "` + pluginTestOtherPluginID + `"]}`}
)

func assignmentEvent(action, id, changes string) wantAudit {
	return wantAudit{action: action, resourceType: "plugin_assignments", resourceID: id, resourceName: "LuckPerms", changes: changes}
}

const (
	assignmentCreatedChanges = `{"plugin_id": {"from": null, "to": "` + pluginTestPluginID + `"}, "version": {"from": null, "to": "5.4"},
		"required": {"from": null, "to": true}, "server_group_id": {"from": null, "to": "` + auditTestGroupID + `"}}`
	assignmentDeletedChanges = `{"plugin_id": {"from": "` + pluginTestPluginID + `", "to": null}, "version": {"from": "5.4", "to": null},
		"required": {"from": true, "to": null}, "server_group_id": {"from": "` + auditTestGroupID + `", "to": null}}`
	secondAssignmentDeletedChanges = `{"plugin_id": {"from": "` + pluginTestPluginID + `", "to": null}, "version": {"from": "5.4", "to": null},
		"required": {"from": true, "to": null}, "server_group_id": {"from": "` + pluginTestSecondGroupID + `", "to": null}}`
)

func TestPluginAssignmentHandlersRecordAuditEvents(t *testing.T) {
	for _, test := range []struct {
		name       string
		call       scriptedHandlerCall
		setup      func(*scriptedHandlerDB)
		wantStatus int
		wantLog    []string
		want       []wantAudit
	}{
		{
			name: "create", call: createPluginAssignmentCall, wantStatus: http.StatusCreated,
			wantLog: []string{
				"GetServerGroupByIDAndNetwork",
				"Begin", "AcquirePluginTargetAdvisoryLock", "GetPluginByIDAndNetwork", "CreatePluginAssignment", "InsertAuditEvent", "Commit",
			},
			want: []wantAudit{assignmentEvent("plugin_assignments.create", pluginTestAssignmentID, assignmentCreatedChanges)},
		},
		{
			name: "create with a new plugin", call: createPluginAssignmentByDetailsCall, wantStatus: http.StatusCreated,
			wantLog: []string{
				"GetServerGroupByIDAndNetwork",
				"Begin", "AcquirePluginTargetAdvisoryLock", "GetPluginByDetails", "CreatePlugin", "CreatePluginAssignment",
				"InsertAuditEvent", "InsertAuditEvent", "Commit",
			},
			want: []wantAudit{
				{action: "plugins.create", resourceType: "plugins", resourceID: pluginTestPluginID, resourceName: "LuckPerms"},
				assignmentEvent("plugin_assignments.create", pluginTestAssignmentID, assignmentCreatedChanges),
			},
		},
		{
			name: "update", call: updatePluginAssignmentCall, wantStatus: http.StatusOK,
			wantLog: []string{
				"Begin", "GetPluginAssignmentByIDAndNetwork", "AcquirePluginTargetAdvisoryLock", "GetPluginAssignmentByIDAndNetworkForUpdate",
				"GetPluginByIDAndNetwork", "UpdatePluginAssignmentByNetwork", "InsertAuditEvent", "Commit",
			},
			want: []wantAudit{assignmentEvent("plugin_assignments.update", pluginTestAssignmentID, `{"version": {"from": "5.4", "to": "5.5"}}`)},
		},
		{
			name: "update to a new plugin", call: updatePluginAssignmentByDetailsCall, wantStatus: http.StatusOK,
			setup: func(d *scriptedHandlerDB) {
				created := auditTestPlugin(t)
				created.ID = mustScanUUID(t, pluginTestOtherPluginID)
				d.rows["CreatePlugin"] = created
				updated := auditTestPluginAssignment(t)
				updated.PluginID = created.ID
				updated.Version = pgtype.Text{String: "5.5", Valid: true}
				d.rows["UpdatePluginAssignmentByNetwork"] = updated
			},
			wantLog: []string{
				"Begin", "GetPluginAssignmentByIDAndNetwork", "AcquirePluginTargetAdvisoryLock", "GetPluginAssignmentByIDAndNetworkForUpdate",
				"GetPluginByDetails", "CreatePlugin", "UpdatePluginAssignmentByNetwork", "InsertAuditEvent", "InsertAuditEvent", "Commit",
			},
			want: []wantAudit{
				{action: "plugins.create", resourceType: "plugins", resourceID: pluginTestOtherPluginID, resourceName: "LuckPerms"},
				assignmentEvent("plugin_assignments.update", pluginTestAssignmentID, `{
					"plugin_id": {"from": "`+pluginTestPluginID+`", "to": "`+pluginTestOtherPluginID+`"},
					"version": {"from": "5.4", "to": "5.5"}
				}`),
			},
		},
		{
			name: "delete", call: deletePluginAssignmentCall, wantStatus: http.StatusOK,
			wantLog: []string{
				"Begin", "GetPluginAssignmentByIDAndNetwork", "AcquirePluginTargetAdvisoryLock", "GetPluginAssignmentByIDAndNetworkForUpdate",
				"DeletePluginAssignmentByNetwork", "GetPluginByIDAndNetwork", "InsertAuditEvents", "Commit",
			},
			want: []wantAudit{assignmentEvent("plugin_assignments.delete", pluginTestAssignmentID, assignmentDeletedChanges)},
		},
		{
			name: "bulk create records only created assignments", call: bulkCreatePluginAssignmentsCall, wantStatus: http.StatusCreated,
			wantLog: []string{
				"GetServerGroupByIDAndNetwork", "GetServerGroupByIDAndNetwork",
				"Begin", "AcquirePluginTargetAdvisoryLock", "AcquirePluginTargetAdvisoryLock",
				"GetPluginByIDAndNetwork", "CreatePluginAssignmentIfNotExists",
				"GetPluginByIDAndNetwork", "CreatePluginAssignmentIfNotExists",
				"InsertAuditEvents", "Commit",
			},
			want: []wantAudit{assignmentEvent("plugin_assignments.create", pluginTestAssignmentID, assignmentCreatedChanges)},
		},
		{
			name: "bulk delete records each deleted assignment", call: bulkDeletePluginAssignmentsCall, wantStatus: http.StatusOK,
			wantLog: []string{
				"Begin",
				"GetPluginAssignmentByIDAndNetwork", "GetPluginAssignmentByIDAndNetwork", "GetPluginAssignmentByIDAndNetwork",
				"AcquirePluginTargetAdvisoryLock", "AcquirePluginTargetAdvisoryLock", "BulkDeletePluginAssignmentsByNetwork",
				"GetPluginByIDAndNetwork", "InsertAuditEvents", "Commit",
			},
			want: []wantAudit{
				assignmentEvent("plugin_assignments.delete", pluginTestAssignmentID, assignmentDeletedChanges),
				assignmentEvent("plugin_assignments.delete", pluginTestAssignmentTwoID, secondAssignmentDeletedChanges),
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newPluginAssignmentHandlerDB(t)
			if test.setup != nil {
				test.setup(d)
			}

			response := test.call.serve(t, d.request())

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			require.Equal(t, test.wantLog, d.log)
			requireAudits(t, d, test.want...)
			requireNoAuditSecrets(t, d, "plugin-source-token")
		})
	}
}

func TestPluginAssignmentHandlersRecordNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name       string
		call       scriptedHandlerCall
		setup      func(*scriptedHandlerDB)
		wantStatus int
	}{
		{name: "create without a target", call: scriptedHandlerCall{handler: createPluginAssignmentCall.handler, method: http.MethodPost,
			path: "/v0/plugin-assignments", body: `{"plugin_id": "` + pluginTestPluginID + `"}`}, wantStatus: http.StatusBadRequest},
		{name: "create a duplicate", call: createPluginAssignmentCall,
			setup: func(d *scriptedHandlerDB) { d.rows["CreatePluginAssignment"] = uniqueViolation() }, wantStatus: http.StatusConflict},
		{name: "update without a plugin reference", call: scriptedHandlerCall{handler: updatePluginAssignmentCall.handler, method: http.MethodPut,
			path: "/v0/plugin-assignments", query: pluginAssignmentTestQuery, body: `{}`}, wantStatus: http.StatusBadRequest},
		{name: "delete an assignment deleted concurrently", call: deletePluginAssignmentCall,
			setup:      func(d *scriptedHandlerDB) { d.rows["GetPluginAssignmentByIDAndNetworkForUpdate"] = pgx.ErrNoRows },
			wantStatus: http.StatusNotFound},
		{name: "bulk create without plugins", call: scriptedHandlerCall{handler: bulkCreatePluginAssignmentsCall.handler, method: http.MethodPost,
			path: "/v0/plugin-assignments/bulk-create", body: `{"plugins": [], "server_group_ids": ["` + auditTestGroupID + `"]}`}, wantStatus: http.StatusBadRequest},
		{name: "bulk delete an invalid ID", call: scriptedHandlerCall{handler: bulkDeletePluginAssignmentsCall.handler, method: http.MethodPost,
			path: "/v0/plugin-assignments/bulk-delete", body: `{"assignment_ids": ["not-a-uuid"]}`}, wantStatus: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newPluginAssignmentHandlerDB(t)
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

// newCollectionAssignmentHandlerDB returns a fake that stores the test
// collection with the test plugin as its member, installed on the test group.
func newCollectionAssignmentHandlerDB(t *testing.T) *scriptedHandlerDB {
	t.Helper()
	d := newScriptedHandlerDB(t)
	collectionAssignment := auditTestCollectionAssignment(t)
	pluginAssignment := auditTestPluginAssignment(t)
	d.rows["GetPluginCollectionByIDAndNetwork"] = auditTestPluginCollection(t)
	d.rows["GetServerGroupByIDAndNetwork"] = auditTestServerGroup(t)
	d.rows["CreatePluginCollectionAssignment"] = collectionAssignment
	d.rows["GetPluginCollectionAssignmentByIDAndNetwork"] = collectionAssignment
	d.rows["GetPluginCollectionAssignmentByIDAndNetworkForUpdate"] = collectionAssignment
	d.lists["ListPluginCollectionPluginsWithDetailsForCollectionByNetwork"] = []any{db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkRow{
		ID:                 mustScanUUID(t, pluginTestMemberID),
		McNetworkID:        mustScanUUID(t, auditTestNetworkID),
		PluginCollectionID: mustScanUUID(t, pluginTestCollectionID),
		PluginID:           mustScanUUID(t, pluginTestPluginID),
		Version:            pgtype.Text{String: "5.4", Valid: true},
		Required:           true,
		PluginName:         "LuckPerms",
		SourceType:         "URL",
		SourceValue:        auditTestSecretPluginSource,
	}}
	// Only the first group lacks the collection and its plugin.
	onFirstGroup := func(row any) func([]any) []any {
		return func(args []any) []any {
			if args[2].(pgtype.UUID).String() == pluginTestSecondGroupID {
				return nil
			}
			return []any{row}
		}
	}
	d.lists["CreatePluginCollectionAssignmentIfNotExists"] = onFirstGroup(collectionAssignment)
	d.lists["CreatePluginAssignmentIfNotExists"] = onFirstGroup(pluginAssignment)
	d.lists["ListPluginCollectionAssignmentsWithDetailsForNetwork"] = []any{db.ListPluginCollectionAssignmentsWithDetailsForNetworkRow{
		ID:                   collectionAssignment.ID,
		McNetworkID:          collectionAssignment.McNetworkID,
		PluginCollectionID:   collectionAssignment.PluginCollectionID,
		ServerGroupID:        collectionAssignment.ServerGroupID,
		PluginCollectionName: "essentials",
	}}
	return d
}

var (
	installCollectionCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleCreatePluginCollectionAssignment, method: http.MethodPost,
		path: "/v0/plugin-collection-assignments",
		body: `{"plugin_collection_id": "` + pluginTestCollectionID + `", "server_group_id": "` + auditTestGroupID + `"}`}
	bulkInstallCollectionCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleBulkCreatePluginCollectionAssignments, method: http.MethodPost,
		path: "/v0/plugin-collection-assignments/bulk-create",
		body: `{"plugin_collection_id": "` + pluginTestCollectionID + `", "server_group_ids": ["` + auditTestGroupID + `", "` + pluginTestSecondGroupID + `"]}`}
	reapplyCollectionsCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleReapplyPluginCollectionAssignments, method: http.MethodPost,
		path: "/v0/plugin-collection-assignments/reapply", body: `{}`}
	uninstallCollectionCall = scriptedHandlerCall{handler: (*HTTPNetworkScopedRequest).handleDeletePluginCollectionAssignment, method: http.MethodDelete,
		path: "/v0/plugin-collection-assignments", query: "assignment_id=" + pluginTestCollectionAssignmentID}
)

func collectionAssignmentEvent(action, changes string) wantAudit {
	return wantAudit{action: action, resourceType: "plugin_assignments", resourceID: pluginTestCollectionAssignmentID, resourceName: "essentials", changes: changes}
}

func TestCollectionAssignmentHandlersRecordNothingOnRejection(t *testing.T) {
	for _, test := range []struct {
		name       string
		call       scriptedHandlerCall
		setup      func(*scriptedHandlerDB)
		wantStatus int
	}{
		{name: "install twice", call: installCollectionCall,
			setup: func(d *scriptedHandlerDB) { d.rows["CreatePluginCollectionAssignment"] = uniqueViolation() }, wantStatus: http.StatusConflict},
		{name: "bulk install without targets", call: scriptedHandlerCall{handler: bulkInstallCollectionCall.handler, method: http.MethodPost,
			path: "/v0/plugin-collection-assignments/bulk-create", body: `{"plugin_collection_id": "` + pluginTestCollectionID + `"}`},
			wantStatus: http.StatusBadRequest},
		{name: "reapply an invalid collection ID", call: scriptedHandlerCall{handler: reapplyCollectionsCall.handler, method: http.MethodPost,
			path: "/v0/plugin-collection-assignments/reapply", body: `{"plugin_collection_id": "not-a-uuid"}`}, wantStatus: http.StatusBadRequest},
		{name: "uninstall an assignment deleted concurrently", call: uninstallCollectionCall,
			setup: func(d *scriptedHandlerDB) {
				d.rows["GetPluginCollectionAssignmentByIDAndNetworkForUpdate"] = pgx.ErrNoRows
			},
			wantStatus: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newCollectionAssignmentHandlerDB(t)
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

func TestReapplyRecordsOnlyCollectionAssignmentsItAddedTo(t *testing.T) {
	d := newCollectionAssignmentHandlerDB(t)
	upToDate := auditTestCollectionAssignment(t)
	upToDate.ID = mustScanUUID(t, pluginTestAssignmentTwoID)
	upToDate.ServerGroupID = mustScanUUID(t, pluginTestSecondGroupID)
	rows := d.lists["ListPluginCollectionAssignmentsWithDetailsForNetwork"].([]any)
	d.lists["ListPluginCollectionAssignmentsWithDetailsForNetwork"] = append(rows, db.ListPluginCollectionAssignmentsWithDetailsForNetworkRow{
		ID:                   upToDate.ID,
		McNetworkID:          upToDate.McNetworkID,
		PluginCollectionID:   upToDate.PluginCollectionID,
		ServerGroupID:        upToDate.ServerGroupID,
		PluginCollectionName: "essentials",
	})

	response := reapplyCollectionsCall.serve(t, d.request())

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	requireAudits(t, d,
		collectionAssignmentEvent("plugin_assignments.reapply_collection", ""),
		assignmentEvent("plugin_assignments.create", pluginTestAssignmentID, assignmentCreatedChanges))
}
