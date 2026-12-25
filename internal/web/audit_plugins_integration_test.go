//go:build integration

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

const (
	pluginAuditIntegrationPluginID = "61000000-0000-0000-0000-000000000001"
	pluginAuditIntegrationSource   = "https://deploy:integration-token@plugins.example.com/luckperms.jar"
)

// pluginAuditFixture is the PATCH timestamp fixture plus one plugin.
type pluginAuditFixture struct {
	patchTimestampFixture
	pluginID pgtype.UUID
}

func seedPluginAuditFixture(t *testing.T, database testsupport.DBTX) pluginAuditFixture {
	t.Helper()
	base, err := seedPatchTimestampFixture(t.Context(), database)
	require.NoError(t, err)
	fixture := pluginAuditFixture{patchTimestampFixture: base, pluginID: mustScanUUID(t, pluginAuditIntegrationPluginID)}
	_, err = database.Exec(t.Context(),
		`INSERT INTO plugins (id, mc_network_id, name, source_type, source_value) VALUES ($1, $2, 'LuckPerms', 'URL', $3)`,
		fixture.pluginID, fixture.networkID, pluginAuditIntegrationSource)
	require.NoError(t, err)
	return fixture
}

// failAuditInserts stores an audit event and makes scoped reuse its ID, so
// the next audit insert fails on the primary key.
func failAuditInserts(t *testing.T, scoped *HTTPNetworkScopedRequest) {
	t.Helper()
	seedAuditCollisionEvent(t, scoped)
	scoped.idGenerator = &auditIDGenerator{id: auditCollisionEventID}
}

// requireOnlyTakenAuditEvent checks that no event besides the one
// failAuditInserts stored exists.
func requireOnlyTakenAuditEvent(t *testing.T, scoped *HTTPNetworkScopedRequest) {
	t.Helper()
	events := listAllAuditEvents(t, scoped)
	require.Len(t, events, 1)
	require.Equal(t, auditCollisionEventID, events[0].ID.String())
}

// serveAuditIntegration calls handler with method, path, and body.
func serveAuditIntegration(
	t *testing.T,
	scoped *HTTPNetworkScopedRequest,
	handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request),
	method, path, body string,
) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler(scoped, recorder, httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body)))
	return recorder
}

// requireSingleAuditEvent checks that exactly one event exists, by the
// fixture's API key, and returns it.
func requireSingleAuditEvent(t *testing.T, scoped *HTTPNetworkScopedRequest, action, resourceType, resourceID, resourceName string) db.AuditEvent {
	t.Helper()
	events := listAllAuditEvents(t, scoped)
	require.Len(t, events, 1)
	event := events[0]
	require.Equal(t, action, event.Action)
	require.Equal(t, resourceType, event.ResourceType)
	require.Equal(t, resourceID, event.ResourceID)
	require.Equal(t, pgtype.Text{String: resourceName, Valid: resourceName != ""}, event.ResourceName)
	require.Equal(t, "api_key", event.ActorType)
	require.Equal(t, patchTimestampAPIKeyID, event.ActorID)
	return event
}

type pluginAuditIntegrationCase struct {
	name    string
	method  string
	path    string
	body    string
	handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
}

var pluginWriteIntegrationCases = []struct {
	pluginAuditIntegrationCase
	wantAction  string
	wantName    string
	wantChanges string
}{
	{
		pluginAuditIntegrationCase: pluginAuditIntegrationCase{name: "update", method: http.MethodPut, path: "/v0/plugins?plugin_id=" + pluginAuditIntegrationPluginID,
			body:    `{"name": "LuckPerms-Legacy", "source_type": "URL", "source_value": "` + pluginAuditIntegrationSource + `"}`,
			handler: (*HTTPNetworkScopedRequest).handleUpdatePlugin},
		wantAction: "plugins.update", wantName: "LuckPerms-Legacy",
		wantChanges: `{"name": {"from": "LuckPerms", "to": "LuckPerms-Legacy"}}`,
	},
	{
		pluginAuditIntegrationCase: pluginAuditIntegrationCase{name: "delete", method: http.MethodDelete, path: "/v0/plugins?plugin_id=" + pluginAuditIntegrationPluginID,
			handler: (*HTTPNetworkScopedRequest).handleDeletePlugin},
		wantAction: "plugins.delete", wantName: "LuckPerms",
		wantChanges: `{"name": {"from": "LuckPerms", "to": null}, "source_type": {"from": "URL", "to": null}, "source_value": {"changed": true}}`,
	},
}

func TestPluginWritesRecordAuditEvents(t *testing.T) {
	for _, test := range pluginWriteIntegrationCases {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedPluginAuditFixture(t, database)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

				response := serveAuditIntegration(t, scoped, test.handler, test.method, test.path, test.body)

				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				event := requireSingleAuditEvent(t, scoped, test.wantAction, "plugins", pluginAuditIntegrationPluginID, test.wantName)
				require.JSONEq(t, test.wantChanges, string(event.Changes))
				require.NotContains(t, string(event.Changes), "integration-token")
				return nil
			}))
		})
	}
}

func TestPluginCreateRecordsAuditEvent(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		fixture := seedPluginAuditFixture(t, database)
		scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

		response := serveAuditIntegration(t, scoped, (*HTTPNetworkScopedRequest).handleCreatePlugin, http.MethodPost, "/v0/plugins",
			`{"name": "ViaVersion", "source_type": "URL", "source_value": "`+pluginAuditIntegrationSource+`"}`)

		require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
		created, err := scoped.queries.GetPluginByDetails(t.Context(), "ViaVersion", "URL", pluginAuditIntegrationSource)
		require.NoError(t, err)
		event := requireSingleAuditEvent(t, scoped, "plugins.create", "plugins", created.ID.String(), "ViaVersion")
		require.JSONEq(t, `{"name": {"from": null, "to": "ViaVersion"}, "source_type": {"from": null, "to": "URL"}, "source_value": {"changed": true}}`,
			string(event.Changes))
		return nil
	}))
}

func TestPluginWritesRollBackWhenAuditInsertFails(t *testing.T) {
	cases := []pluginAuditIntegrationCase{{
		name: "create", method: http.MethodPost, path: "/v0/plugins",
		body:    `{"name": "ViaVersion", "source_type": "URL", "source_value": "x"}`,
		handler: (*HTTPNetworkScopedRequest).handleCreatePlugin,
	}}
	for _, test := range pluginWriteIntegrationCases {
		cases = append(cases, test.pluginAuditIntegrationCase)
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedPluginAuditFixture(t, database)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				before, err := scoped.queries.ListPlugins(t.Context())
				require.NoError(t, err)
				failAuditInserts(t, scoped)

				response := serveAuditIntegration(t, scoped, test.handler, test.method, test.path, test.body)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				after, err := scoped.queries.ListPlugins(t.Context())
				require.NoError(t, err)
				require.Equal(t, before, after, "the write must roll back with the failed audit insert")
				requireOnlyTakenAuditEvent(t, scoped)
				return nil
			}))
		})
	}
}

const pluginCollectionAuditIntegrationID = "61000000-0000-0000-0000-000000000002"

// seedPluginCollection adds the collection "essentials" to the fixture.
func seedPluginCollection(t *testing.T, database testsupport.DBTX, fixture pluginAuditFixture) pgtype.UUID {
	t.Helper()
	id := mustScanUUID(t, pluginCollectionAuditIntegrationID)
	_, err := database.Exec(t.Context(),
		`INSERT INTO plugin_collections (id, mc_network_id, name) VALUES ($1, $2, 'essentials')`, id, fixture.networkID)
	require.NoError(t, err)
	return id
}

var pluginCollectionWriteIntegrationCases = []struct {
	pluginAuditIntegrationCase
	wantStatus  int
	wantAction  string
	wantName    string
	wantChanges string
}{
	{
		pluginAuditIntegrationCase: pluginAuditIntegrationCase{name: "update", method: http.MethodPut,
			path: "/v0/plugin-collections?plugin_collection_id=" + pluginCollectionAuditIntegrationID, body: `{"name": "basics"}`,
			handler: (*HTTPNetworkScopedRequest).handleUpdatePluginCollection},
		wantStatus: http.StatusOK, wantAction: "plugins.update_collection", wantName: "basics",
		wantChanges: `{"name": {"from": "essentials", "to": "basics"}}`,
	},
	{
		pluginAuditIntegrationCase: pluginAuditIntegrationCase{name: "delete", method: http.MethodDelete,
			path:    "/v0/plugin-collections?plugin_collection_id=" + pluginCollectionAuditIntegrationID,
			handler: (*HTTPNetworkScopedRequest).handleDeletePluginCollection},
		wantStatus: http.StatusOK, wantAction: "plugins.delete_collection", wantName: "essentials",
		wantChanges: `{"name": {"from": "essentials", "to": null}}`,
	},
}

func TestPluginCollectionWritesRecordAuditEvents(t *testing.T) {
	for _, test := range pluginCollectionWriteIntegrationCases {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedPluginAuditFixture(t, database)
				seedPluginCollection(t, database, fixture)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

				response := serveAuditIntegration(t, scoped, test.handler, test.method, test.path, test.body)

				require.Equal(t, test.wantStatus, response.Code, response.Body.String())
				event := requireSingleAuditEvent(t, scoped, test.wantAction, "plugins", pluginCollectionAuditIntegrationID, test.wantName)
				require.JSONEq(t, test.wantChanges, string(event.Changes))
				return nil
			}))
		})
	}
}

func TestPluginCollectionWritesRollBackWhenAuditInsertFails(t *testing.T) {
	cases := []pluginAuditIntegrationCase{{
		name: "create", method: http.MethodPost, path: "/v0/plugin-collections", body: `{"name": "basics"}`,
		handler: (*HTTPNetworkScopedRequest).handleCreatePluginCollection,
	}}
	for _, test := range pluginCollectionWriteIntegrationCases {
		cases = append(cases, test.pluginAuditIntegrationCase)
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedPluginAuditFixture(t, database)
				seedPluginCollection(t, database, fixture)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				before, err := scoped.queries.ListPluginCollections(t.Context())
				require.NoError(t, err)
				failAuditInserts(t, scoped)

				response := serveAuditIntegration(t, scoped, test.handler, test.method, test.path, test.body)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				after, err := scoped.queries.ListPluginCollections(t.Context())
				require.NoError(t, err)
				require.Equal(t, before, after, "the write must roll back with the failed audit insert")
				requireOnlyTakenAuditEvent(t, scoped)
				return nil
			}))
		})
	}
}

const pluginCollectionMemberAuditIntegrationID = "61000000-0000-0000-0000-000000000003"

// seedPluginCollectionMember adds the fixture's plugin to the collection.
func seedPluginCollectionMember(t *testing.T, database testsupport.DBTX, fixture pluginAuditFixture, collectionID pgtype.UUID) {
	t.Helper()
	_, err := database.Exec(t.Context(), `
		INSERT INTO plugin_collection_plugins (id, mc_network_id, plugin_collection_id, plugin_id, version, required)
		VALUES ($1, $2, $3, $4, '5.4', true)`,
		pluginCollectionMemberAuditIntegrationID, fixture.networkID, collectionID, fixture.pluginID)
	require.NoError(t, err)
}

const addNewPluginToCollectionBody = `{"plugin_collection_id": "` + pluginCollectionAuditIntegrationID + `",
	"plugin_name": "ViaVersion", "source_type": "URL", "source_value": "` + pluginAuditIntegrationSource + `"}`

func TestCollectionMembershipRecordsAuditEvents(t *testing.T) {
	t.Run("add a new plugin", func(t *testing.T) {
		require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
			fixture := seedPluginAuditFixture(t, database)
			seedPluginCollection(t, database, fixture)
			scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

			response := serveAuditIntegration(t, scoped, (*HTTPNetworkScopedRequest).handleCreatePluginCollectionPlugin,
				http.MethodPost, "/v0/plugin-collection-plugins", addNewPluginToCollectionBody)

			require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
			created, err := scoped.queries.GetPluginByDetails(t.Context(), "ViaVersion", "URL", pluginAuditIntegrationSource)
			require.NoError(t, err)
			events := listAllAuditEvents(t, scoped)
			require.Len(t, events, 2)
			actions := map[string]db.AuditEvent{events[0].Action: events[0], events[1].Action: events[1]}
			require.Equal(t, created.ID.String(), actions["plugins.create"].ResourceID)
			added := actions["plugins.add_collection_plugin"]
			require.Equal(t, pluginCollectionAuditIntegrationID, added.ResourceID)
			var changes map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(added.Changes, &changes))
			require.JSONEq(t, `{"from": null, "to": "ViaVersion"}`, string(changes["plugin_name"]))
			for _, event := range events {
				require.NotContains(t, string(event.Changes), "integration-token")
			}
			return nil
		}))
	})

	t.Run("remove", func(t *testing.T) {
		require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
			fixture := seedPluginAuditFixture(t, database)
			collectionID := seedPluginCollection(t, database, fixture)
			seedPluginCollectionMember(t, database, fixture, collectionID)
			scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

			response := serveAuditIntegration(t, scoped, (*HTTPNetworkScopedRequest).handleDeletePluginCollectionPlugin,
				http.MethodDelete, "/v0/plugin-collection-plugins?plugin_collection_plugin_id="+pluginCollectionMemberAuditIntegrationID, "")

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			event := requireSingleAuditEvent(t, scoped, "plugins.remove_collection_plugin", "plugins", pluginCollectionAuditIntegrationID, "essentials")
			require.JSONEq(t, `{
				"plugin_collection_plugin_id": {"from": "`+pluginCollectionMemberAuditIntegrationID+`", "to": null},
				"plugin_id": {"from": "`+pluginAuditIntegrationPluginID+`", "to": null},
				"plugin_name": {"from": "LuckPerms", "to": null},
				"version": {"from": "5.4", "to": null},
				"required": {"from": true, "to": null}
			}`, string(event.Changes))
			return nil
		}))
	})
}

func TestCollectionMembershipRollsBackWhenAuditInsertFails(t *testing.T) {
	for _, test := range []pluginAuditIntegrationCase{
		{name: "add a new plugin", method: http.MethodPost, path: "/v0/plugin-collection-plugins", body: addNewPluginToCollectionBody,
			handler: (*HTTPNetworkScopedRequest).handleCreatePluginCollectionPlugin},
		{name: "remove", method: http.MethodDelete, path: "/v0/plugin-collection-plugins?plugin_collection_plugin_id=" + pluginCollectionMemberAuditIntegrationID,
			handler: (*HTTPNetworkScopedRequest).handleDeletePluginCollectionPlugin},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedPluginAuditFixture(t, database)
				collectionID := seedPluginCollection(t, database, fixture)
				seedPluginCollectionMember(t, database, fixture, collectionID)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				plugins, err := scoped.queries.ListPlugins(t.Context())
				require.NoError(t, err)
				members, err := scoped.queries.ListPluginCollectionPlugins(t.Context(), collectionID)
				require.NoError(t, err)
				failAuditInserts(t, scoped)

				response := serveAuditIntegration(t, scoped, test.handler, test.method, test.path, test.body)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				pluginsAfter, err := scoped.queries.ListPlugins(t.Context())
				require.NoError(t, err)
				require.Equal(t, plugins, pluginsAfter, "no plugin may be created")
				membersAfter, err := scoped.queries.ListPluginCollectionPlugins(t.Context(), collectionID)
				require.NoError(t, err)
				require.Equal(t, members, membersAfter, "the membership change must roll back")
				requireOnlyTakenAuditEvent(t, scoped)
				return nil
			}))
		})
	}
}

const pluginAssignmentAuditIntegrationID = "61000000-0000-0000-0000-000000000004"

// seedPluginAssignment assigns the fixture's plugin to its server group.
func seedPluginAssignment(t *testing.T, database testsupport.DBTX, fixture pluginAuditFixture) {
	t.Helper()
	_, err := database.Exec(t.Context(), `
		INSERT INTO plugin_assignments (id, mc_network_id, plugin_id, server_group_id, version, required)
		VALUES ($1, $2, $3, $4, '5.4', true)`,
		pluginAssignmentAuditIntegrationID, fixture.networkID, fixture.pluginID, fixture.serverGroupID)
	require.NoError(t, err)
}

// pluginAssignmentIntegrationNames names pluginAssignmentIntegrationCases.
var pluginAssignmentIntegrationNames = []string{"create", "update", "update to a new plugin", "delete", "bulk create", "bulk delete"}

func pluginAssignmentIntegrationCases(fixture pluginAuditFixture) []pluginAuditIntegrationCase {
	assignment := "/v0/plugin-assignments?assignment_id=" + pluginAssignmentAuditIntegrationID
	return []pluginAuditIntegrationCase{
		{name: "create", method: http.MethodPost, path: "/v0/plugin-assignments", handler: (*HTTPNetworkScopedRequest).handleCreatePluginAssignment,
			body: `{"plugin_id": "` + pluginAuditIntegrationPluginID + `", "persistent_server_id": "` + fixture.persistentServerID.String() + `"}`},
		{name: "update", method: http.MethodPut, path: assignment, handler: (*HTTPNetworkScopedRequest).handleUpdatePluginAssignment,
			body: `{"plugin_id": "` + pluginAuditIntegrationPluginID + `", "version": "5.5", "required": true}`},
		{name: "update to a new plugin", method: http.MethodPut, path: assignment, handler: (*HTTPNetworkScopedRequest).handleUpdatePluginAssignment,
			body: `{"plugin_name": "ViaVersion", "source_type": "URL", "source_value": "` + pluginAuditIntegrationSource + `", "version": "5.5", "required": true}`},
		{name: "delete", method: http.MethodDelete, path: assignment, handler: (*HTTPNetworkScopedRequest).handleDeletePluginAssignment},
		{name: "bulk create", method: http.MethodPost, path: "/v0/plugin-assignments/bulk-create",
			handler: (*HTTPNetworkScopedRequest).handleBulkCreatePluginAssignments,
			body: `{"plugins": [{"plugin_name": "ViaVersion", "source_type": "URL", "source_value": "` + pluginAuditIntegrationSource + `"}],
				"server_group_ids": ["` + fixture.serverGroupID.String() + `"], "persistent_server_ids": ["` + fixture.persistentServerID.String() + `"]}`},
		{name: "bulk delete", method: http.MethodPost, path: "/v0/plugin-assignments/bulk-delete",
			handler: (*HTTPNetworkScopedRequest).handleBulkDeletePluginAssignments,
			body:    `{"assignment_ids": ["` + pluginAssignmentAuditIntegrationID + `"]}`},
	}
}

func TestPluginAssignmentWritesRecordAuditEvents(t *testing.T) {
	wantActions := map[string][]string{
		"create":                 {"plugin_assignments.create"},
		"update":                 {"plugin_assignments.update"},
		"update to a new plugin": {"plugins.create", "plugin_assignments.update"},
		"delete":                 {"plugin_assignments.delete"},
		"bulk create":            {"plugins.create", "plugin_assignments.create", "plugin_assignments.create"},
		"bulk delete":            {"plugin_assignments.delete"},
	}
	for _, name := range pluginAssignmentIntegrationNames {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedPluginAuditFixture(t, database)
				seedPluginAssignment(t, database, fixture)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				var test pluginAuditIntegrationCase
				for _, candidate := range pluginAssignmentIntegrationCases(fixture) {
					if candidate.name == name {
						test = candidate
					}
				}

				response := serveAuditIntegration(t, scoped, test.handler, test.method, test.path, test.body)

				require.Less(t, response.Code, 300, response.Body.String())
				events := listAllAuditEvents(t, scoped)
				var actions []string
				for _, event := range events {
					actions = append(actions, event.Action)
					require.Equal(t, patchTimestampAPIKeyID, event.ActorID)
					require.NotContains(t, string(event.Changes), "integration-token")
				}
				require.ElementsMatch(t, wantActions[name], actions)
				if name == "update" {
					require.JSONEq(t, `{"version": {"from": "5.4", "to": "5.5"}}`, string(events[0].Changes))
					require.Equal(t, pgtype.Text{String: "LuckPerms", Valid: true}, events[0].ResourceName)
				}
				if name == "update to a new plugin" {
					created, updated := events[0], events[1]
					if created.Action != "plugins.create" {
						created, updated = updated, created
					}
					require.Equal(t, pgtype.Text{String: "ViaVersion", Valid: true}, created.ResourceName)
					require.Equal(t, pgtype.Text{String: "ViaVersion", Valid: true}, updated.ResourceName)
					require.JSONEq(t, `{
						"plugin_id": {"from": "`+pluginAuditIntegrationPluginID+`", "to": "`+created.ResourceID+`"},
						"version": {"from": "5.4", "to": "5.5"}
					}`, string(updated.Changes))
				}
				return nil
			}))
		})
	}
}

func TestPluginAssignmentWritesRollBackWhenAuditInsertFails(t *testing.T) {
	for _, name := range pluginAssignmentIntegrationNames {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedPluginAuditFixture(t, database)
				seedPluginAssignment(t, database, fixture)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				var test pluginAuditIntegrationCase
				for _, candidate := range pluginAssignmentIntegrationCases(fixture) {
					if candidate.name == name {
						test = candidate
					}
				}
				assignments, err := scoped.queries.ListPluginAssignmentsWithDetails(t.Context())
				require.NoError(t, err)
				plugins, err := scoped.queries.ListPlugins(t.Context())
				require.NoError(t, err)
				failAuditInserts(t, scoped)

				response := serveAuditIntegration(t, scoped, test.handler, test.method, test.path, test.body)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				assignmentsAfter, err := scoped.queries.ListPluginAssignmentsWithDetails(t.Context())
				require.NoError(t, err)
				require.Equal(t, assignments, assignmentsAfter, "the assignment change must roll back")
				pluginsAfter, err := scoped.queries.ListPlugins(t.Context())
				require.NoError(t, err)
				require.Equal(t, plugins, pluginsAfter, "no plugin may be created")
				requireOnlyTakenAuditEvent(t, scoped)
				return nil
			}))
		})
	}
}

const pluginCollectionAssignmentAuditIntegrationID = "61000000-0000-0000-0000-000000000005"

// seedInstalledCollection adds the collection with the fixture's plugin as
// its member and installs it on the fixture's server group, without
// materializing the plugin assignment.
func seedInstalledCollection(t *testing.T, database testsupport.DBTX, fixture pluginAuditFixture) {
	t.Helper()
	collectionID := seedPluginCollection(t, database, fixture)
	seedPluginCollectionMember(t, database, fixture, collectionID)
	_, err := database.Exec(t.Context(), `
		INSERT INTO plugin_collection_assignments (id, mc_network_id, plugin_collection_id, server_group_id)
		VALUES ($1, $2, $3, $4)`,
		pluginCollectionAssignmentAuditIntegrationID, fixture.networkID, collectionID, fixture.serverGroupID)
	require.NoError(t, err)
}

var collectionAssignmentIntegrationNames = []string{"install", "bulk install", "reapply", "uninstall"}

func collectionAssignmentIntegrationCase(fixture pluginAuditFixture, name string) (pluginAuditIntegrationCase, []string) {
	switch name {
	case "install":
		return pluginAuditIntegrationCase{method: http.MethodPost, path: "/v0/plugin-collection-assignments",
			handler: (*HTTPNetworkScopedRequest).handleCreatePluginCollectionAssignment,
			body:    `{"plugin_collection_id": "` + pluginCollectionAuditIntegrationID + `", "persistent_server_id": "` + fixture.persistentServerID.String() + `"}`,
		}, []string{"plugin_assignments.install_collection", "plugin_assignments.create"}
	case "bulk install":
		return pluginAuditIntegrationCase{method: http.MethodPost, path: "/v0/plugin-collection-assignments/bulk-create",
			handler: (*HTTPNetworkScopedRequest).handleBulkCreatePluginCollectionAssignments,
			body: `{"plugin_collection_id": "` + pluginCollectionAuditIntegrationID + `",
				"server_group_ids": ["` + fixture.serverGroupID.String() + `"], "persistent_server_ids": ["` + fixture.persistentServerID.String() + `"]}`,
		}, []string{"plugin_assignments.install_collection", "plugin_assignments.create", "plugin_assignments.create"}
	case "reapply":
		return pluginAuditIntegrationCase{method: http.MethodPost, path: "/v0/plugin-collection-assignments/reapply", body: `{}`,
			handler: (*HTTPNetworkScopedRequest).handleReapplyPluginCollectionAssignments,
		}, []string{"plugin_assignments.reapply_collection", "plugin_assignments.create"}
	default:
		return pluginAuditIntegrationCase{method: http.MethodDelete,
			path:    "/v0/plugin-collection-assignments?assignment_id=" + pluginCollectionAssignmentAuditIntegrationID,
			handler: (*HTTPNetworkScopedRequest).handleDeletePluginCollectionAssignment,
		}, []string{"plugin_assignments.uninstall_collection"}
	}
}

func TestCollectionAssignmentWritesRecordAuditEvents(t *testing.T) {
	for _, name := range collectionAssignmentIntegrationNames {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedPluginAuditFixture(t, database)
				seedInstalledCollection(t, database, fixture)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				test, wantActions := collectionAssignmentIntegrationCase(fixture, name)

				response := serveAuditIntegration(t, scoped, test.handler, test.method, test.path, test.body)

				require.Less(t, response.Code, 300, response.Body.String())
				var actions []string
				for _, event := range listAllAuditEvents(t, scoped) {
					actions = append(actions, event.Action)
					if event.Action != "plugin_assignments.create" {
						require.Equal(t, pgtype.Text{String: "essentials", Valid: true}, event.ResourceName)
					}
				}
				require.ElementsMatch(t, wantActions, actions)
				return nil
			}))
		})
	}
}

func TestCollectionAssignmentWritesRollBackWhenAuditInsertFails(t *testing.T) {
	for _, name := range collectionAssignmentIntegrationNames {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedPluginAuditFixture(t, database)
				seedInstalledCollection(t, database, fixture)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				test, _ := collectionAssignmentIntegrationCase(fixture, name)
				collectionAssignments, err := scoped.queries.ListPluginCollectionAssignments(t.Context())
				require.NoError(t, err)
				assignments, err := scoped.queries.ListPluginAssignmentsWithDetails(t.Context())
				require.NoError(t, err)
				failAuditInserts(t, scoped)

				response := serveAuditIntegration(t, scoped, test.handler, test.method, test.path, test.body)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				collectionAssignmentsAfter, err := scoped.queries.ListPluginCollectionAssignments(t.Context())
				require.NoError(t, err)
				require.Equal(t, collectionAssignments, collectionAssignmentsAfter, "the collection install must roll back")
				assignmentsAfter, err := scoped.queries.ListPluginAssignmentsWithDetails(t.Context())
				require.NoError(t, err)
				require.Equal(t, assignments, assignmentsAfter, "materialized assignments must roll back")
				requireOnlyTakenAuditEvent(t, scoped)
				return nil
			}))
		})
	}
}

func TestReapplyThatAddsNothingRecordsNoEvent(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		fixture := seedPluginAuditFixture(t, database)
		seedInstalledCollection(t, database, fixture)
		// The collection's only member is already assigned to the group.
		seedPluginAssignment(t, database, fixture)
		scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

		response := serveAuditIntegration(t, scoped, (*HTTPNetworkScopedRequest).handleReapplyPluginCollectionAssignments,
			http.MethodPost, "/v0/plugin-collection-assignments/reapply", `{}`)

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Empty(t, listAllAuditEvents(t, scoped))
		return nil
	}))
}
