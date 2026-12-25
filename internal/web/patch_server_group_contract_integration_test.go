//go:build integration

package web

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/networkpassword"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	patchServerGroupPasswordA = "network-a-password"
	patchServerGroupPasswordB = "network-b-password"
)

type patchServerGroupContractFixture struct {
	networkAID       string
	networkBID       string
	serverGroupID    string
	blueprintGroupID string
	blueprintID      string
}

func TestPatchServerGroupHTTPContract(t *testing.T) {
	fixedTime := time.Date(2030, time.April, 5, 6, 7, 8, 9000000, time.UTC)
	fixture := patchServerGroupContractFixture{
		networkAID:       "10000000-0000-0000-0000-000000000011",
		networkBID:       "10000000-0000-0000-0000-000000000012",
		serverGroupID:    "20000000-0000-0000-0000-000000000011",
		blueprintGroupID: "20000000-0000-0000-0000-000000000012",
		blueprintID:      "30000000-0000-0000-0000-000000000011",
	}

	for _, test := range patchServerGroupContractScenarios(fixture) {
		t.Run(test.name, func(t *testing.T) {
			err := webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				if err := seedPatchServerGroupContract(t.Context(), database, fixture); err != nil {
					return err
				}
				handler := newPatchServerGroupContractHandler(database, fixedTime)
				response := exercisePatchServerGroupRoute(handler, test)
				assertHTTPContract(t, response, test.want)
				if test.want.status == http.StatusOK {
					assertPatchServerGroupPersisted(
						t,
						database,
						test.groupID,
						fixedTime,
						patchServerGroupPersistedExpectation(test.name, fixture),
					)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func newPatchServerGroupContractHandler(
	database testsupport.DBTX,
	fixedTime time.Time,
) http.Handler {
	queries := db.New(database)
	server := &HTTPServer{
		scopeFactory:         networkscope.NewFactory(database, nil),
		txBeginner:           database.(networkTransactionBeginner),
		publisher:            events.NewEventPublisher(nil, nil, nil),
		networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil),
		commitReporter:       &recordingCommitReporter{},
		clock:                clock.NewFixed(fixedTime),
	}
	route := scopedRoute{
		pattern:    "PATCH /v0/server-groups",
		operation:  "patch_server_group",
		permission: scopedPermissionWithResolver(auth.ResourceServerGroups, auth.ActionWrite, requiredUUIDQueryResourceID("server_group_id")),
		handler:    (*HTTPNetworkScopedRequest).handlePatchServerGroup,
	}
	mux := http.NewServeMux()
	registerScopedRoutes(mux, []scopedRoute{route}, server.networkScoped)
	return mux
}

func exercisePatchServerGroupRoute(
	handler http.Handler,
	test patchServerGroupScenario,
) *httptest.ResponseRecorder {
	path := "/v0/server-groups"
	if test.groupID != "" {
		path += "?server_group_id=" + test.groupID
	}
	request := httptest.NewRequest(http.MethodPatch, path, bytes.NewBufferString(test.body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Network-ID", test.networkID)
	request.Header.Set("X-Network-Credential", test.password)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func assertPatchServerGroupPersisted(
	t *testing.T,
	database testsupport.DBTX,
	groupID string,
	fixedTime time.Time,
	want patchServerGroupPersistedContract,
) {
	t.Helper()

	id := pgtype.UUID{}
	require.NoError(t, id.Scan(groupID), "parse persisted server-group ID")
	persisted, err := db.New(database).GetServerGroup(t.Context(), id)
	require.NoError(t, err, "load persisted server-group after successful PATCH")
	got := patchServerGroupPersistedContract{
		name:               persisted.Name,
		serverType:         persisted.Type,
		minMemory:          persisted.MinMemory,
		maxMemory:          persisted.MaxMemory,
		maxPlayers:         persisted.MaxPlayers,
		priority:           persisted.Priority,
		tags:               persisted.Tags,
		properties:         decodePersistedJSON(t, persisted.Properties, "server-group properties"),
		deploymentStrategy: persisted.DeploymentStrategy,
		deployment:         decodePersistedJSON(t, persisted.DeploymentConfig, "server-group deployment"),
		scaling:            decodePersistedJSON(t, persisted.ScalingConfig, "server-group scaling"),
		workflows:          decodePersistedJSON(t, persisted.WorkflowsConfig, "server-group workflows"),
		sourceType:         persisted.SourceType,
		blueprintID:        persistedUUIDString(persisted.BlueprintID),
		image:              persistedTextString(persisted.Image),
		active:             persisted.Active,
	}
	assert.Equal(
		t,
		want,
		got,
		"successful PATCH persists every deliberate server-group field and nested value",
	)
	assert.Equal(
		t,
		fixedTime.UnixNano(),
		persisted.UpdatedAt.Time.UnixNano(),
		"successful PATCH persists the fixed update instant",
	)
}

func seedPatchServerGroupContract(
	ctx context.Context,
	database testsupport.DBTX,
	f patchServerGroupContractFixture,
) error {
	passwordA := networkpassword.Hash(patchServerGroupPasswordA)
	passwordB := networkpassword.Hash(patchServerGroupPasswordB)

	statements := []struct {
		name string
		sql  string
		args []any
	}{
		{
			name: "networks",
			sql: `INSERT INTO mc_networks (id, name, created_at, updated_at)
				VALUES ($1, 'contract-a', $3, $3), ($2, 'contract-b', $3, $3)`,
			args: []any{f.networkAID, f.networkBID, contractCreatedAt()},
		},
		{
			name: "network passwords",
			sql: `INSERT INTO mc_network_passwords (mc_network_id, password_hash, password_sha256, name, active, created_at, updated_at)
				VALUES ($1, '', $3, 'primary', true, $5, $5), ($2, '', $4, 'primary', true, $5, $5)`,
			args: []any{f.networkAID, f.networkBID, passwordA, passwordB, contractCreatedAt()},
		},
		{
			name: "blueprint",
			sql: `INSERT INTO blueprints (
					id, mc_network_id, name, configurator, minecraft_version, server_url,
					server_software, software_version, runtime_config, workflow_steps, created_at, updated_at
				) VALUES ($1, $2, 'server-group-contract-blueprint', 'builtin', '1.21.4',
					'https://example.invalid/server.jar', 'paper', '1.21.4-1', '{"flags":["a"]}',
					ARRAY['prepare'], $3, $3)`,
			args: []any{f.blueprintID, f.networkAID, contractCreatedAt()},
		},
		{
			name: "server groups",
			sql: `INSERT INTO server_groups (
					id, mc_network_id, name, type, min_memory, max_memory, max_players, priority,
					tags, properties, deployment_strategy, deployment_config, scaling_config,
					workflows_config, source_type, blueprint_id, image, active, created_at, updated_at
				) VALUES
					($1, $4, 'target-group', 'SERVER', 512, 2048, 20, 5,
					 ARRAY['original','stable'], '{"alpha":"original","keep":true}', 'replace',
					 '{"strategy":"replace","hosts":[{"name":"host-a","priority":1}]}',
					 '{"min_servers":1,"max_servers":3,"scaling_mode":"SERVERS","available_slots":10,"player_threshold":0.8,"scale_down":{"idle_time":"3m","ignore_players":false}}',
					 '{"when":{"start":["start-old"],"stop":["stop-old"]},"manual":["manual-old"]}',
					 'image', NULL, 'example/original:1', true, $6, $6),
					($2, $4, 'blueprint-group', 'SERVER', 1024, 2048, 30, 6,
					 ARRAY['blueprint'], '{"kind":"blueprint"}', 'replace',
					 '{"strategy":"replace","hosts":[]}',
					 '{"min_servers":0,"max_servers":2,"scaling_mode":"SERVERS","available_slots":5,"player_threshold":0.5,"scale_down":{"idle_time":"4m","ignore_players":false}}',
					 '{"when":{"start":[],"stop":[]},"manual":[]}',
					 'blueprint', $5, NULL, true, $6, $6),
					($3, $4, 'conflict-group', 'SERVER', 512, 1024, 10, 1,
					 ARRAY[]::TEXT[], '{}', 'replace', '{"strategy":"replace","hosts":[]}',
					 '{"min_servers":0,"max_servers":1,"scaling_mode":"SERVERS","available_slots":1,"player_threshold":0.5,"scale_down":{"idle_time":"1m","ignore_players":false}}',
					 '{"when":{"start":[],"stop":[]},"manual":[]}',
					 'image', NULL, 'example/conflict:1', true, $6, $6)`,
			args: []any{
				f.serverGroupID,
				f.blueprintGroupID,
				"20000000-0000-0000-0000-000000000013",
				f.networkAID,
				f.blueprintID,
				contractCreatedAt(),
			},
		},
	}
	for _, statement := range statements {
		if _, err := database.Exec(ctx, statement.sql, statement.args...); err != nil {
			return fmt.Errorf("seed PATCH server-group %s: %w", statement.name, err)
		}
	}
	return nil
}

func contractCreatedAt() time.Time {
	return time.Date(2001, time.February, 3, 4, 5, 6, 7000000, time.UTC)
}
