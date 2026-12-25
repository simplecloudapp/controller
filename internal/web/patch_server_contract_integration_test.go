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
	patchServerPasswordA = "server-network-a-password"
	patchServerPasswordB = "server-network-b-password"
)

type patchServerContractFixture struct {
	networkAID                string
	networkBID                string
	serverGroupAID            string
	serverGroupBID            string
	persistentServerConfigID  string
	serverID                  string
	persistentServerID        string
	invalidPropertiesServerID string
	crossNetworkServerID      string
}

type patchServerClockAlignedMetricsStore struct {
	cache.MetricsStore
	updatedAt time.Time
}

func (s patchServerClockAlignedMetricsStore) GetServerMetrics(
	ctx context.Context,
	serverID string,
) (cache.ServerMetrics, error) {
	metrics, err := s.MetricsStore.GetServerMetrics(ctx, serverID)
	if err == nil {
		metrics.UpdatedAt = s.updatedAt
	}
	return metrics, err
}

func TestPatchServerHTTPContract(t *testing.T) {
	fixedTime := time.Date(2032, time.June, 7, 8, 9, 10, 11000000, time.UTC)
	fixture := patchServerContractFixture{
		networkAID:                "12000000-0000-0000-0000-000000000011",
		networkBID:                "12000000-0000-0000-0000-000000000012",
		serverGroupAID:            "22000000-0000-0000-0000-000000000011",
		serverGroupBID:            "22000000-0000-0000-0000-000000000012",
		persistentServerConfigID:  "32000000-0000-0000-0000-000000000011",
		serverID:                  "42000000-0000-0000-0000-000000000011",
		persistentServerID:        "42000000-0000-0000-0000-000000000012",
		invalidPropertiesServerID: "42000000-0000-0000-0000-000000000013",
		crossNetworkServerID:      "42000000-0000-0000-0000-000000000014",
	}

	for _, test := range patchServerContractScenarios(fixture) {
		t.Run(test.name, func(t *testing.T) {
			err := webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				if err := seedPatchServerContract(t.Context(), database, fixture); err != nil {
					return err
				}
				handler := newPatchServerContractHandler(
					t,
					database,
					fixture,
					fixedTime,
				)
				response := exercisePatchServerRoute(handler, test)
				assertHTTPContract(t, response, test.want)
				if test.want.status == http.StatusOK {
					assertPatchServerPersisted(
						t,
						database,
						test.serverID,
						fixedTime,
						patchServerPersistedExpectation(test.name),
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

func newPatchServerContractHandler(
	t *testing.T,
	database testsupport.DBTX,
	f patchServerContractFixture,
	fixedTime time.Time,
) http.Handler {
	t.Helper()

	store := cache.NewMemoryStore(time.Minute, 20)
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close memory store: %v", err)
		}
	})
	metricsStore := patchServerClockAlignedMetricsStore{
		MetricsStore: cache.NewMetricsStore(store, time.Minute),
		updatedAt:    fixedTime,
	}
	if err := metricsStore.SetServerMetrics(t.Context(), f.serverID, cache.ServerMetrics{
		CPUUsage:     12.5,
		MemoryUsage:  768,
		LastActivity: contractCreatedAt().Add(2 * time.Hour),
		PlayerCount:  7,
	}); err != nil {
		t.Fatalf("seed target server metrics: %v", err)
	}

	queries := db.New(database)
	txBeginner, ok := database.(networkTransactionBeginner)
	require.True(t, ok, "integration database supports nested transactions")
	server := &HTTPServer{
		scopeFactory:         networkscope.NewFactory(database, nil),
		txBeginner:           txBeginner,
		publisher:            events.NewEventPublisher(nil, metricsStore, nil),
		networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil),
		metricsStore:         metricsStore,
		metadataStore:        cache.NewMetadataStore(store, time.Minute),
		commitReporter:       &recordingCommitReporter{},
		clock:                clock.NewFixed(fixedTime),
	}
	route := scopedRoute{
		pattern:   "PATCH /v0/servers",
		operation: "patch_server",
		handler:   (*HTTPNetworkScopedRequest).handlePatchServer,
	}
	mux := http.NewServeMux()
	registerScopedRoutes(mux, []scopedRoute{route}, server.networkScoped)
	return mux
}

func exercisePatchServerRoute(
	handler http.Handler,
	test patchServerScenario,
) *httptest.ResponseRecorder {
	path := "/v0/servers"
	if test.serverID != "" {
		path += "?server_id=" + test.serverID
	}
	request := httptest.NewRequest(http.MethodPatch, path, bytes.NewBufferString(test.body))
	request.Header.Set("Content-Type", "application/json")
	if test.networkID != "" {
		request.Header.Set("X-Network-ID", test.networkID)
	}
	if test.password != "" {
		request.Header.Set("X-Network-Credential", test.password)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func assertPatchServerPersisted(
	t *testing.T,
	database testsupport.DBTX,
	serverID string,
	wantUpdatedAt time.Time,
	want patchServerPersistedContract,
) {
	t.Helper()

	id := pgtype.UUID{}
	require.NoError(t, id.Scan(serverID), "parse persisted server ID")
	persisted, err := db.New(database).GetServerByUniqueId(t.Context(), id)
	require.NoError(t, err, "load persisted server after successful PATCH")
	got := patchServerPersistedContract{
		minMemory:  persisted.MinMemory,
		maxMemory:  persisted.MaxMemory,
		maxPlayers: persisted.MaxPlayers,
		properties: decodePersistedJSON(t, persisted.Properties, "server properties"),
		state:      persisted.State,
	}
	assert.Equal(
		t,
		want,
		got,
		"successful PATCH persists every deliberate server field and nested value",
	)
	assert.Equal(
		t,
		wantUpdatedAt.UnixNano(),
		persisted.UpdatedAt.Time.UnixNano(),
		"successful PATCH persists the expected update instant",
	)
}

func seedPatchServerContract(
	ctx context.Context,
	database testsupport.DBTX,
	f patchServerContractFixture,
) error {
	passwordA := networkpassword.Hash(patchServerPasswordA)
	passwordB := networkpassword.Hash(patchServerPasswordB)

	for _, statement := range patchServerSeedStatements(f, passwordA, passwordB) {
		if _, err := database.Exec(ctx, statement.sql, statement.args...); err != nil {
			return fmt.Errorf("seed PATCH server %s: %w", statement.name, err)
		}
	}
	return nil
}

type patchServerSeedStatement struct {
	name string
	sql  string
	args []any
}

func patchServerSeedStatements(
	f patchServerContractFixture,
	passwordA []byte,
	passwordB []byte,
) []patchServerSeedStatement {
	createdAt := contractCreatedAt()
	return []patchServerSeedStatement{
		patchServerNetworksSeedStatement(f, passwordA, passwordB, createdAt),
		patchServerGroupsSeedStatement(f, createdAt),
		patchServerPersistentConfigSeedStatement(f, createdAt),
		patchServerRecordsSeedStatement(f, createdAt),
	}
}

func patchServerNetworksSeedStatement(
	f patchServerContractFixture,
	passwordA []byte,
	passwordB []byte,
	createdAt time.Time,
) patchServerSeedStatement {
	return patchServerSeedStatement{
		name: "networks and passwords",
		sql: `WITH inserted_networks AS (
				INSERT INTO mc_networks (id, name, created_at, updated_at)
				VALUES ($1, 'server-contract-a', $5, $5),
				       ($2, 'server-contract-b', $5, $5)
			)
			INSERT INTO mc_network_passwords
				(mc_network_id, password_hash, password_sha256, name, active, created_at, updated_at)
			VALUES ($1, '', $3, 'primary', true, $5, $5),
			       ($2, '', $4, 'primary', true, $5, $5)`,
		args: []any{f.networkAID, f.networkBID, passwordA, passwordB, createdAt},
	}
}

func patchServerGroupsSeedStatement(
	f patchServerContractFixture,
	createdAt time.Time,
) patchServerSeedStatement {
	return patchServerSeedStatement{
		name: "server groups",
		sql: `INSERT INTO server_groups (
				id, mc_network_id, name, type, min_memory, max_memory, max_players, priority,
				tags, properties, deployment_strategy, deployment_config, scaling_config,
				workflows_config, source_type, image, active, created_at, updated_at
			) VALUES
				($1, $3, 'server-group-a', 'SERVER', 512, 2048, 20, 5,
				 ARRAY['original','stable'], '{"group":"a"}', 'replace',
				 '{"strategy":"replace","hosts":[]}',
				 '{"min_servers":1,"max_servers":3,"scaling_mode":"SERVERS","available_slots":10,"player_threshold":0.8,"scale_down":{"idle_time":"3m","ignore_players":false}}',
				 '{"when":{"start":["start-old"],"stop":["stop-old"]},"manual":["manual-old"]}',
				 'image', 'example/group-a:1', true, $5, $5),
				($2, $4, 'server-group-b', 'SERVER', 512, 2048, 20, 6,
				 ARRAY['cross'], '{"group":"b"}', 'replace',
				 '{"strategy":"replace","hosts":[]}',
				 '{"min_servers":0,"max_servers":2,"scaling_mode":"SERVERS","available_slots":5,"player_threshold":0.5,"scale_down":{"idle_time":"4m","ignore_players":false}}',
				 '{"when":{"start":[],"stop":[]},"manual":[]}',
				 'image', 'example/group-b:1', true, $5, $5)`,
		args: []any{f.serverGroupAID, f.serverGroupBID, f.networkAID, f.networkBID, createdAt},
	}
}

func patchServerPersistentConfigSeedStatement(
	f patchServerContractFixture,
	createdAt time.Time,
) patchServerSeedStatement {
	return patchServerSeedStatement{
		name: "persistent server config",
		sql: `INSERT INTO persistent_servers (
				id, mc_network_id, name, type, min_memory, max_memory, max_players, priority,
				tags, properties, workflows_config, source_type, image, active, created_at, updated_at
			) VALUES ($1, $2, 'persistent-parent', 'SERVER', 1024, 3072, 30, 7,
				ARRAY['persistent'], '{"parent":"persistent"}',
				'{"when":{"start":["prepare"],"stop":["archive"]},"manual":["snapshot"]}',
				'image', 'example/persistent:1', true, $3, $3)`,
		args: []any{f.persistentServerConfigID, f.networkAID, createdAt},
	}
}

func patchServerRecordsSeedStatement(
	f patchServerContractFixture,
	createdAt time.Time,
) patchServerSeedStatement {
	return patchServerSeedStatement{
		name: "servers",
		sql: `INSERT INTO servers (
				id, mc_network_id, server_group_id, persistent_server_id, numerical_id,
				ip, port, min_memory, max_memory, max_players, properties, state,
				created_at, updated_at
			) VALUES
				($1, $5, $7, NULL, 11, '192.0.2.10', 25565, 512, 2048, 20,
				 '{"alpha":"original","keep":true}', 'AVAILABLE', $9, $9),
				($2, $5, NULL, $8, 1, '192.0.2.11', 25566, 1024, 3072, 30,
				 '{"persistent":"original"}', 'AVAILABLE', $9, $9),
				($3, $5, $7, NULL, 12, NULL, NULL, 512, 2048, 20,
				 '[]', 'AVAILABLE', $9, $9),
				($4, $6, $10, NULL, 11, '192.0.2.12', 25567, 512, 2048, 20,
				 '{"cross":true}', 'AVAILABLE', $9, $9)`,
		args: []any{
			f.serverID,
			f.persistentServerID,
			f.invalidPropertiesServerID,
			f.crossNetworkServerID,
			f.networkAID,
			f.networkBID,
			f.serverGroupAID,
			f.persistentServerConfigID,
			createdAt,
			f.serverGroupBID,
		},
	}
}
