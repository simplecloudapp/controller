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

const (
	blueprintAuditIntegrationID  = "62000000-0000-0000-0000-000000000001"
	blueprintAuditIntegrationURL = "https://deploy:integration-url-token@downloads.example.com/paper.jar"
)

const blueprintAuditIntegrationBody = `{
	"name": "paper-2", "configurator": "paper-configurator", "minecraft_version": "1.21.7",
	"server_url": "` + blueprintAuditIntegrationURL + `", "server_software": "PAPER", "software_version": "1.21.7-15",
	"runtime_config": {"type": "java", "with": {"token": "integration-option-secret"}},
	"workflow_steps": ["download"]
}`

// seedAuditBlueprint adds the blueprint "paper" with runtimeConfig to the
// PATCH timestamp fixture.
func seedAuditBlueprint(t *testing.T, database testsupport.DBTX, runtimeConfig string) patchTimestampFixture {
	t.Helper()
	fixture, err := seedPatchTimestampFixture(t.Context(), database)
	require.NoError(t, err)
	_, err = database.Exec(t.Context(), `
		INSERT INTO blueprints (id, mc_network_id, name, configurator, minecraft_version, server_url,
			server_software, software_version, runtime_config, workflow_steps)
		VALUES ($1, $2, 'paper', 'paper-configurator', '1.21.7', $3, 'PAPER', '1.21.7-15', $4, '{download}')`,
		blueprintAuditIntegrationID, fixture.networkID, blueprintAuditIntegrationURL, runtimeConfig)
	require.NoError(t, err)
	return fixture
}

const blueprintAuditIntegrationRuntime = `{"type": "java", "with": {"token": "integration-option-secret"}}`

var blueprintWriteIntegrationCases = []struct {
	pluginAuditIntegrationCase
	wantAction  string
	wantName    string
	wantChanges string
}{
	{
		pluginAuditIntegrationCase: pluginAuditIntegrationCase{name: "update", method: http.MethodPut,
			path: "/v0/blueprints?blueprint_id=" + blueprintAuditIntegrationID, body: blueprintAuditIntegrationBody,
			handler: (*HTTPNetworkScopedRequest).handleUpdateBlueprint},
		wantAction: "blueprints.update", wantName: "paper-2", wantChanges: `{"name": {"from": "paper", "to": "paper-2"}}`,
	},
	{
		pluginAuditIntegrationCase: pluginAuditIntegrationCase{name: "patch", method: http.MethodPatch,
			path: "/v0/blueprints?blueprint_id=" + blueprintAuditIntegrationID, body: `{"server_software": "FOLIA"}`,
			handler: (*HTTPNetworkScopedRequest).handlePatchBlueprint},
		wantAction: "blueprints.update", wantName: "paper", wantChanges: `{"server_software": {"from": "PAPER", "to": "FOLIA"}}`,
	},
	{
		pluginAuditIntegrationCase: pluginAuditIntegrationCase{name: "delete", method: http.MethodDelete,
			path:    "/v0/blueprints?blueprint_id=" + blueprintAuditIntegrationID,
			handler: (*HTTPNetworkScopedRequest).handleDeleteBlueprint},
		wantAction: "blueprints.delete", wantName: "paper",
	},
}

func TestBlueprintWritesRecordAuditEvents(t *testing.T) {
	for _, test := range blueprintWriteIntegrationCases {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedAuditBlueprint(t, database, blueprintAuditIntegrationRuntime)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

				response := serveAuditIntegration(t, scoped, test.handler, test.method, test.path, test.body)

				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				event := requireSingleAuditEvent(t, scoped, test.wantAction, "blueprints", blueprintAuditIntegrationID, test.wantName)
				if test.wantChanges != "" {
					require.JSONEq(t, test.wantChanges, string(event.Changes))
				} else {
					require.Len(t, decodeAuditChanges(t, event.Changes), len(blueprintAuditFields))
				}
				require.NotContains(t, string(event.Changes), "integration-url-token")
				require.NotContains(t, string(event.Changes), "integration-option-secret")
				return nil
			}))
		})
	}
}

func TestBlueprintCreateRecordsAuditEvent(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		fixture, err := seedPatchTimestampFixture(t.Context(), database)
		require.NoError(t, err)
		scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

		response := serveAuditIntegration(t, scoped, (*HTTPNetworkScopedRequest).handleCreateBlueprint,
			http.MethodPost, "/v0/blueprints", blueprintAuditIntegrationBody)

		require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
		blueprints, err := scoped.queries.ListBlueprints(t.Context())
		require.NoError(t, err)
		require.Len(t, blueprints, 1)
		event := requireSingleAuditEvent(t, scoped, "blueprints.create", "blueprints", blueprints[0].ID.String(), "paper-2")
		require.Len(t, decodeAuditChanges(t, event.Changes), len(blueprintAuditFields))
		require.NotContains(t, string(event.Changes), "integration-url-token")
		return nil
	}))
}

func TestBlueprintWritesRollBackWhenAuditInsertFails(t *testing.T) {
	cases := []pluginAuditIntegrationCase{{
		name: "create", method: http.MethodPost, path: "/v0/blueprints",
		body:    strings.Replace(blueprintAuditIntegrationBody, `"paper-2"`, `"velocity"`, 1),
		handler: (*HTTPNetworkScopedRequest).handleCreateBlueprint,
	}}
	for _, test := range blueprintWriteIntegrationCases {
		cases = append(cases, test.pluginAuditIntegrationCase)
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedAuditBlueprint(t, database, blueprintAuditIntegrationRuntime)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				before, err := scoped.queries.ListBlueprints(t.Context())
				require.NoError(t, err)
				failAuditInserts(t, scoped)

				response := serveAuditIntegration(t, scoped, test.handler, test.method, test.path, test.body)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				after, err := scoped.queries.ListBlueprints(t.Context())
				require.NoError(t, err)
				require.Equal(t, before, after, "the write must roll back with the failed audit insert")
				requireOnlyTakenAuditEvent(t, scoped)
				return nil
			}))
		})
	}
}

func TestBlueprintWritesRepairCorruptStoredRuntimeConfig(t *testing.T) {
	// Valid JSONB, but its options are not the object they must be.
	const corrupt = `{"type": "java", "with": [1e400]}`
	for _, test := range []pluginAuditIntegrationCase{
		{name: "update", method: http.MethodPut, path: "/v0/blueprints?blueprint_id=" + blueprintAuditIntegrationID,
			body: blueprintAuditIntegrationBody, handler: (*HTTPNetworkScopedRequest).handleUpdateBlueprint},
		{name: "patch", method: http.MethodPatch, path: "/v0/blueprints?blueprint_id=" + blueprintAuditIntegrationID,
			body: `{"runtime_config": {"type": "java", "with": {}}}`, handler: (*HTTPNetworkScopedRequest).handlePatchBlueprint},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture := seedAuditBlueprint(t, database, corrupt)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

				response := serveAuditIntegration(t, scoped, test.handler, test.method, test.path, test.body)

				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				events := listAllAuditEvents(t, scoped)
				require.Len(t, events, 1)
				require.JSONEq(t, `{"from": null, "to": "1.21.7"}`, string(decodeAuditChanges(t, events[0].Changes)["minecraft_version"]),
					"unreadable before values record the new values from null")
				require.NotContains(t, string(events[0].Changes), "1e400")
				return nil
			}))
		})
	}
}
