//go:build integration

package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/testsupport"

	"github.com/stretchr/testify/require"
)

// implicitPluginIntegrationJSON adds a plugin by details that does not exist
// yet and the fixture's collection to a create request.
const implicitPluginIntegrationJSON = `"plugins": [{"plugin_name": "ViaVersion", "source_type": "URL", "source_value": "` + pluginAuditIntegrationSource + `"}],
	"plugin_collection_ids": ["` + pluginCollectionAuditIntegrationID + `"],
	"active": false`

type implicitPluginInstallCase struct {
	name       string
	path       string
	body       string
	handler    func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	wantCreate string
}

var implicitPluginInstallCases = []implicitPluginInstallCase{
	{name: "server group", path: "/v0/server-groups", handler: (*HTTPNetworkScopedRequest).handleCreateServerGroup, wantCreate: "server_groups.create",
		body: strings.Replace(strings.Replace(serverGroupAuditIntegrationBody, `"timestamp-group"`, `"created-group"`, 1), `"active": false`, implicitPluginIntegrationJSON, 1)},
	{name: "persistent server", path: "/v0/persistent-servers", handler: (*HTTPNetworkScopedRequest).handleCreatePersistentServer, wantCreate: "persistent_servers.create",
		body: strings.Replace(strings.Replace(persistentAuditIntegrationBody, `"timestamp-persistent"`, `"created-persistent"`, 1), `"active": false`, implicitPluginIntegrationJSON, 1)},
}

func TestCreatesRecordImplicitPluginInstalls(t *testing.T) {
	for _, test := range implicitPluginInstallCases {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedPluginAuditFixture(t, database)
				collectionID := seedPluginCollection(t, database, fixture)
				seedPluginCollectionMember(t, database, fixture, collectionID)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

				response := serveAuditIntegration(t, scoped, test.handler, http.MethodPost, test.path, test.body)

				require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
				var actions []string
				for _, event := range listAllAuditEvents(t, scoped) {
					actions = append(actions, event.Action)
					require.NotContains(t, string(event.Changes), "integration-token")
				}
				// The direct plugin and the collection's member each get an assignment.
				require.ElementsMatch(t, []string{
					test.wantCreate, "plugins.create", "plugin_assignments.install_collection",
					"plugin_assignments.create", "plugin_assignments.create",
				}, actions)
				return nil
			}))
		})
	}
}

func TestCreatesWithPluginsRollBackWhenAuditInsertFails(t *testing.T) {
	for _, test := range implicitPluginInstallCases {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedPluginAuditFixture(t, database)
				collectionID := seedPluginCollection(t, database, fixture)
				seedPluginCollectionMember(t, database, fixture, collectionID)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				plugins, err := scoped.queries.ListPlugins(t.Context())
				require.NoError(t, err)
				failAuditInserts(t, scoped)

				response := serveAuditIntegration(t, scoped, test.handler, http.MethodPost, test.path, test.body)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				pluginsAfter, err := scoped.queries.ListPlugins(t.Context())
				require.NoError(t, err)
				require.Equal(t, plugins, pluginsAfter, "no plugin may be created")
				assignments, err := scoped.queries.ListPluginAssignmentsWithDetails(t.Context())
				require.NoError(t, err)
				require.Empty(t, assignments, "no assignment may be created")
				collectionAssignments, err := scoped.queries.ListPluginCollectionAssignments(t.Context())
				require.NoError(t, err)
				require.Empty(t, collectionAssignments, "no collection may be installed")
				requireOnlyTakenAuditEvent(t, scoped)
				return nil
			}))
		})
	}
}
