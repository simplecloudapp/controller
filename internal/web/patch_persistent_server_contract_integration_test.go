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
	"controller-v2/internal/cache"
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
	patchPersistentServerPasswordA = "persistent-network-a-password"
	patchPersistentServerPasswordB = "persistent-network-b-password"
)

type patchPersistentServerContractFixture struct {
	networkAID                  string
	networkBID                  string
	persistentServerID          string
	blueprintPersistentServerID string
	blueprintID                 string
	serverhostAID               string
	serverhostBID               string
	serverhostCrossNetworkID    string
}

func TestPatchPersistentServerHTTPContract(t *testing.T) {
	fixedTime := time.Date(2031, time.May, 6, 7, 8, 9, 10000000, time.UTC)
	fixture := patchPersistentServerContractFixture{
		networkAID:                  "11000000-0000-0000-0000-000000000011",
		networkBID:                  "11000000-0000-0000-0000-000000000012",
		persistentServerID:          "21000000-0000-0000-0000-000000000011",
		blueprintPersistentServerID: "21000000-0000-0000-0000-000000000012",
		blueprintID:                 "31000000-0000-0000-0000-000000000011",
		serverhostAID:               "41000000-0000-0000-0000-000000000011",
		serverhostBID:               "41000000-0000-0000-0000-000000000012",
		serverhostCrossNetworkID:    "41000000-0000-0000-0000-000000000013",
	}

	for _, test := range patchPersistentServerContractScenarios(fixture) {
		t.Run(test.name, func(t *testing.T) {
			err := webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				if err := seedPatchPersistentServerContract(t.Context(), database, fixture); err != nil {
					return err
				}
				handler := newPatchPersistentServerContractHandler(t, database, fixedTime)
				response := exercisePatchPersistentServerRoute(handler, test)
				assertHTTPContract(t, response, test.want)
				if test.want.status == http.StatusOK {
					assertPatchPersistentServerPersisted(
						t,
						database,
						test.persistentServerID,
						fixedTime,
						patchPersistentServerPersistedExpectation(test.name, fixture),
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

func newPatchPersistentServerContractHandler(
	t *testing.T,
	database testsupport.DBTX,
	fixedTime time.Time,
) http.Handler {
	t.Helper()

	store := cache.NewMemoryStore(time.Minute, 20)
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close memory store: %v", err)
		}
	})
	queries := db.New(database)
	txBeginner, ok := database.(networkTransactionBeginner)
	require.True(t, ok, "integration database supports nested transactions")
	server := &HTTPServer{
		scopeFactory:         networkscope.NewFactory(database, nil),
		txBeginner:           txBeginner,
		publisher:            events.NewEventPublisher(nil, nil, nil),
		networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil),
		metricsStore:         cache.NewMetricsStore(store, time.Minute),
		commitReporter:       &recordingCommitReporter{},
		clock:                clock.NewFixed(fixedTime),
	}
	route := scopedRoute{
		pattern:    "PATCH /v0/persistent-servers",
		operation:  "patch_persistent_server",
		permission: scopedPermission(auth.ResourcePersistentServers, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handlePatchPersistentServer,
	}
	mux := http.NewServeMux()
	registerScopedRoutes(mux, []scopedRoute{route}, server.networkScoped)
	return mux
}

func exercisePatchPersistentServerRoute(
	handler http.Handler,
	test patchPersistentServerScenario,
) *httptest.ResponseRecorder {
	path := "/v0/persistent-servers"
	if test.persistentServerID != "" {
		path += "?persistent_server_id=" + test.persistentServerID
	}
	request := httptest.NewRequest(http.MethodPatch, path, bytes.NewBufferString(test.body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Network-ID", test.networkID)
	request.Header.Set("X-Network-Credential", test.password)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func assertPatchPersistentServerPersisted(
	t *testing.T,
	database testsupport.DBTX,
	persistentServerID string,
	fixedTime time.Time,
	want patchPersistentServerPersistedContract,
) {
	t.Helper()

	id := pgtype.UUID{}
	require.NoError(t, id.Scan(persistentServerID), "parse persisted persistent-server ID")
	persisted, err := db.New(database).GetPersistentServerByUniqueId(t.Context(), id)
	require.NoError(t, err, "load persisted persistent-server after successful PATCH")
	got := patchPersistentServerPersistedContract{
		name:         persisted.Name,
		serverType:   persisted.Type,
		minMemory:    persisted.MinMemory,
		maxMemory:    persisted.MaxMemory,
		maxPlayers:   persisted.MaxPlayers,
		priority:     persisted.Priority,
		tags:         persisted.Tags,
		properties:   decodePersistedJSON(t, persisted.Properties, "persistent-server properties"),
		serverhostID: persistedUUIDString(persisted.ServerhostID),
		workflows:    decodePersistedJSON(t, persisted.WorkflowsConfig, "persistent-server workflows"),
		sourceType:   persisted.SourceType,
		blueprintID:  persistedUUIDString(persisted.BlueprintID),
		image:        persistedTextString(persisted.Image),
		active:       persisted.Active,
	}
	assert.Equal(
		t,
		want,
		got,
		"successful PATCH persists every deliberate persistent-server field and nested value",
	)
	assert.Equal(
		t,
		fixedTime.UnixNano(),
		persisted.UpdatedAt.Time.UnixNano(),
		"successful PATCH persists the fixed update instant",
	)
}

func seedPatchPersistentServerContract(
	ctx context.Context,
	database testsupport.DBTX,
	f patchPersistentServerContractFixture,
) error {
	passwordA := networkpassword.Hash(patchPersistentServerPasswordA)
	passwordB := networkpassword.Hash(patchPersistentServerPasswordB)

	statements := patchPersistentServerSeedStatements(f, passwordA, passwordB)
	for _, statement := range statements {
		if _, err := database.Exec(ctx, statement.sql, statement.args...); err != nil {
			return fmt.Errorf("seed PATCH persistent-server %s: %w", statement.name, err)
		}
	}
	return nil
}

type patchPersistentServerSeedStatement struct {
	name string
	sql  string
	args []any
}

func patchPersistentServerSeedStatements(
	f patchPersistentServerContractFixture,
	passwordA []byte,
	passwordB []byte,
) []patchPersistentServerSeedStatement {
	createdAt := contractCreatedAt()
	statements := patchPersistentServerBaseSeedStatements(f, passwordA, passwordB, createdAt)
	return append(statements, patchPersistentServerRecordsSeedStatement(f, createdAt))
}

func patchPersistentServerBaseSeedStatements(
	f patchPersistentServerContractFixture,
	passwordA []byte,
	passwordB []byte,
	createdAt time.Time,
) []patchPersistentServerSeedStatement {
	return []patchPersistentServerSeedStatement{
		{
			name: "networks",
			sql: `INSERT INTO mc_networks (id, name, created_at, updated_at)
				VALUES ($1, 'persistent-contract-a', $3, $3),
				       ($2, 'persistent-contract-b', $3, $3)`,
			args: []any{f.networkAID, f.networkBID, createdAt},
		},
		{
			name: "network passwords",
			sql: `INSERT INTO mc_network_passwords
					(mc_network_id, password_hash, password_sha256, name, active, created_at, updated_at)
				VALUES ($1, '', $3, 'primary', true, $5, $5),
				       ($2, '', $4, 'primary', true, $5, $5)`,
			args: []any{f.networkAID, f.networkBID, passwordA, passwordB, createdAt},
		},
		{
			name: "serverhosts",
			sql: `INSERT INTO serverhosts
					(id, mc_network_id, host_name, maximum_memory, serverhost_gateway_slug,
					 last_keep_alive, created_at, updated_at)
				VALUES ($1, $4, 'host-a', 8192, 'persistent-host-a', $6, $6, $6),
				       ($2, $4, 'host-b', 16384, 'persistent-host-b', $6, $6, $6),
				       ($3, $5, 'host-cross-network', 8192, 'persistent-host-cross', $6, $6, $6)`,
			args: []any{
				f.serverhostAID,
				f.serverhostBID,
				f.serverhostCrossNetworkID,
				f.networkAID,
				f.networkBID,
				createdAt,
			},
		},
		{
			name: "blueprint",
			sql: `INSERT INTO blueprints (
					id, mc_network_id, name, configurator, minecraft_version, server_url,
					server_software, software_version, runtime_config, workflow_steps, created_at, updated_at
				) VALUES ($1, $2, 'persistent-blueprint', 'builtin', '1.21.4',
					'https://example.invalid/server.jar', 'paper', '1.21.4-1', '{"flags":["a"]}',
					ARRAY['prepare'], $3, $3)`,
			args: []any{f.blueprintID, f.networkAID, createdAt},
		},
	}
}

func patchPersistentServerRecordsSeedStatement(
	f patchPersistentServerContractFixture,
	createdAt time.Time,
) patchPersistentServerSeedStatement {
	return patchPersistentServerSeedStatement{
		name: "persistent servers",
		sql: `INSERT INTO persistent_servers (
				id, mc_network_id, name, type, min_memory, max_memory, max_players, priority,
				tags, properties, serverhost_id, workflows_config, source_type, blueprint_id,
				image, active, created_at, updated_at
			) VALUES
				($1, $5, 'target-persistent', 'SERVER', 512, 2048, 20, 5,
				 ARRAY['original','stable'], '{"alpha":"original","keep":true}', $7,
				 '{"when":{"start":["start-old"],"stop":["stop-old"]},"manual":["manual-old"]}',
				 'image', NULL, 'example/original:1', true, $9, $9),
				($2, $5, 'blueprint-persistent', 'SERVER', 1024, 2048, 30, 6,
				 ARRAY['blueprint'], '{"kind":"blueprint"}', NULL,
				 '{"when":{"start":[],"stop":[]},"manual":[]}',
				 'blueprint', $6, NULL, true, $9, $9),
				($3, $5, 'conflict-persistent', 'SERVER', 512, 1024, 10, 1,
				 ARRAY[]::TEXT[], '{}', NULL, '{"when":{"start":[],"stop":[]},"manual":[]}',
				 'image', NULL, 'example/conflict:1', true, $9, $9),
				($4, $8, 'cross-network-persistent', 'SERVER', 512, 1024, 10, 1,
				 ARRAY[]::TEXT[], '{}', NULL, '{"when":{"start":[],"stop":[]},"manual":[]}',
				 'image', NULL, 'example/cross:1', true, $9, $9)`,
		args: []any{
			f.persistentServerID,
			f.blueprintPersistentServerID,
			"21000000-0000-0000-0000-000000000013",
			"21000000-0000-0000-0000-000000000014",
			f.networkAID,
			f.blueprintID,
			f.serverhostAID,
			f.networkBID,
			createdAt,
		},
	}
}
