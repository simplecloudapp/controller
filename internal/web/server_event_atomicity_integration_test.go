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

	"controller-v2/internal/cache"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/events"
	natspkg "controller-v2/internal/nats"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/networkstate"
	"controller-v2/internal/testsupport"

	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	serverEventAtomicityNetworkID = "71000000-0000-0000-0000-000000000001"
	serverEventAtomicityGroupID   = "72000000-0000-0000-0000-000000000001"
	serverEventAtomicityServerID  = "73000000-0000-0000-0000-000000000001"
)

type serverEventAtomicityCase struct {
	name        string
	method      string
	path        string
	body        string
	handler     func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	wantMessage string
}

func TestServerConfigConversionFailureRollsBackWebMutations(t *testing.T) {
	tests := []serverEventAtomicityCase{
		{
			name:        "replace server properties",
			method:      http.MethodPut,
			path:        "/v0/servers/properties?server_id=" + serverEventAtomicityServerID,
			body:        `{"properties":{"alpha":"replaced"}}`,
			handler:     (*HTTPNetworkScopedRequest).handleUpdateServerProperties,
			wantMessage: "Failed to fetch server configs",
		},
		{
			name:        "patch server properties",
			method:      http.MethodPatch,
			path:        "/v0/servers/properties?server_id=" + serverEventAtomicityServerID,
			body:        `{"properties":{"alpha":"patched","added":true}}`,
			handler:     (*HTTPNetworkScopedRequest).handlePatchServerProperties,
			wantMessage: "Failed to fetch server configs",
		},
		{
			name:        "delete server properties",
			method:      http.MethodDelete,
			path:        "/v0/servers/properties?server_id=" + serverEventAtomicityServerID,
			body:        `{"keys":["remove"]}`,
			handler:     (*HTTPNetworkScopedRequest).handleDeleteServerProperties,
			wantMessage: "Failed to fetch server configs",
		},
		{
			name:        "patch server",
			method:      http.MethodPatch,
			path:        "/v0/servers?server_id=" + serverEventAtomicityServerID,
			body:        `{"max_memory":2048,"properties":{"alpha":"patched"},"state":"STOPPING"}`,
			handler:     (*HTTPNetworkScopedRequest).handlePatchServer,
			wantMessage: "Failed to fetch server configs",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, cleanup())
			})
			require.NoError(t, seedServerEventAtomicityFixture(t, database.DB()))

			scoped, stores := newServerEventAtomicityRequest(t, database)
			subscription := subscribeServerEventAtomicityEvents(t)

			first := exerciseServerEventAtomicityHandler(t, scoped, test)
			second := exerciseServerEventAtomicityHandler(t, scoped, test)

			assertNetworkHandlerJSON(t, first, http.StatusInternalServerError, map[string]any{"error": test.wantMessage})
			assertNetworkHandlerJSON(t, second, http.StatusInternalServerError, map[string]any{"error": test.wantMessage})
			assertServerEventAtomicityState(t, database.DB(), stores)
			assertNoServerEventAtomicityEvent(t, subscription)
		})
	}
}

type serverEventAtomicityStores struct {
	metrics  cache.MetricsStore
	metadata cache.MetadataStore
	raw      cache.Store
}

func seedServerEventAtomicityFixture(t *testing.T, database testsupport.DBTX) error {
	t.Helper()

	statements := []string{
		`INSERT INTO mc_networks (id, name)
		 VALUES ('` + serverEventAtomicityNetworkID + `', 'server-event-atomicity')`,
		`INSERT INTO server_groups (
			id, mc_network_id, name, type, min_memory, max_memory, max_players,
			properties, deployment_strategy, deployment_config, scaling_config,
			workflows_config, source_type, image, active
		 ) VALUES (
			'` + serverEventAtomicityGroupID + `',
			'` + serverEventAtomicityNetworkID + `',
			'atomicity-group', 'SERVER', 512, 1024, 20,
			'{}', 'REPLACE', '{}', '{}',
			'{"when":"invalid"}', 'image', 'example/server', true
		 )`,
		`INSERT INTO servers (
			id, mc_network_id, server_group_id, numerical_id,
			min_memory, max_memory, max_players, properties, state
		 ) VALUES (
			'` + serverEventAtomicityServerID + `',
			'` + serverEventAtomicityNetworkID + `',
			'` + serverEventAtomicityGroupID + `',
			1, 512, 1024, 20, '{"alpha":"original","remove":"yes"}', 'AVAILABLE'
		 )`,
	}
	for index, statement := range statements {
		if _, err := database.Exec(t.Context(), statement); err != nil {
			return fmt.Errorf("seed server event atomicity fixture statement %d: %w", index, err)
		}
	}
	return nil
}

func newServerEventAtomicityRequest(
	t *testing.T,
	database *testsupport.Database,
) (*HTTPNetworkScopedRequest, serverEventAtomicityStores) {
	t.Helper()

	store := cache.NewMemoryStore(time.Minute, 20)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})
	metricsStore := cache.NewMetricsStore(store, time.Minute)
	metadataStore := cache.NewMetadataStore(store, time.Minute)
	require.NoError(t, metricsStore.SetPlayerCount(t.Context(), serverEventAtomicityServerID, 7))
	require.NoError(t, metadataStore.SetServerMetadata(t.Context(), serverEventAtomicityServerID, cache.ServerMetadata{
		ServerID:   serverEventAtomicityServerID,
		ServerName: "cached-atomicity-server",
	}))

	scope, err := networkscope.NewFactory(database.Pool(), store).ForNetwork(serverEventAtomicityNetworkID)
	require.NoError(t, err)
	statusCacheKey := dbscope.ServerStatusSnapshotCacheKey(scope.Queries().NetworkID(), mustPatchUUID(serverEventAtomicityServerID))
	require.NoError(t, store.Set(t.Context(), statusCacheKey, "cached-snapshot", time.Minute))

	natsManager := natspkg.NewConnectionManager(webIntegrationEnvironment.NATS())
	return &HTTPNetworkScopedRequest{
			networkID:  serverEventAtomicityNetworkID,
			scope:      scope,
			queries:    scope.Queries(),
			txBeginner: database.Pool(),
			publisher: events.NewEventPublisher(
				natsManager,
				metricsStore,
				networkstate.NewPrimaryCommitReporter(database.Pool(), natsManager),
			),
			metricsStore:  metricsStore,
			metadataStore: metadataStore,
			clock:         clock.NewFixed(time.Date(2032, time.January, 2, 3, 4, 5, 0, time.UTC)),
			// Audited writes need an identifiable caller. The key needn't exist.
			authResult: AuthResult{IsFullAccess: true, AuthMethod: "password", APIKeyID: patchTimestampAPIKeyID},
		}, serverEventAtomicityStores{
			metrics:  metricsStore,
			metadata: metadataStore,
			raw:      store,
		}
}

func exerciseServerEventAtomicityHandler(
	t *testing.T,
	scoped *HTTPNetworkScopedRequest,
	test serverEventAtomicityCase,
) *httptest.ResponseRecorder {
	t.Helper()

	return exerciseServerEventAtomicityHandlerWithContext(t, scoped, test, t.Context())
}

func exerciseServerEventAtomicityHandlerWithContext(
	t *testing.T,
	scoped *HTTPNetworkScopedRequest,
	test serverEventAtomicityCase,
	ctx context.Context,
) *httptest.ResponseRecorder {
	t.Helper()

	request := httptest.NewRequestWithContext(
		ctx,
		test.method,
		test.path,
		bytes.NewBufferString(test.body),
	)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	test.handler(scoped, recorder, request)
	return recorder
}

func subscribeServerEventAtomicityEvents(t *testing.T) *natsgo.Subscription {
	t.Helper()

	subscription, err := webIntegrationEnvironment.NATS().SubscribeSync(
		serverEventAtomicityNetworkID + ".event.server.*",
	)
	require.NoError(t, err)
	require.NoError(t, webIntegrationEnvironment.NATS().Flush())
	t.Cleanup(func() {
		require.NoError(t, subscription.Unsubscribe())
	})
	return subscription
}

func assertServerEventAtomicityState(
	t *testing.T,
	database testsupport.DBTX,
	stores serverEventAtomicityStores,
) {
	t.Helper()

	serverID := mustPatchUUID(serverEventAtomicityServerID)
	serverRecord, err := db.New(database).GetServerByUniqueId(t.Context(), serverID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"alpha":"original","remove":"yes"}`, string(serverRecord.Properties))
	assert.Equal(t, int64(1024), serverRecord.MaxMemory)
	assert.Equal(t, "AVAILABLE", serverRecord.State)

	playerCount, err := stores.metrics.GetPlayerCount(t.Context(), serverEventAtomicityServerID)
	require.NoError(t, err)
	assert.Equal(t, int64(7), playerCount)

	metadata, err := stores.metadata.GetServerMetadata(t.Context(), serverEventAtomicityServerID)
	require.NoError(t, err)
	assert.Equal(t, "cached-atomicity-server", metadata.ServerName)

	statusCacheKey := dbscope.ServerStatusSnapshotCacheKey(
		mustPatchUUID(serverEventAtomicityNetworkID),
		serverID,
	)
	assert.True(t, stores.raw.Exists(t.Context(), statusCacheKey), "status snapshot cache remains unchanged")
}

func assertNoServerEventAtomicityEvent(t *testing.T, subscription *natsgo.Subscription) {
	t.Helper()

	_, err := subscription.NextMsg(100 * time.Millisecond)
	assert.ErrorIs(t, err, natsgo.ErrTimeout, "unexpected server event")
}
