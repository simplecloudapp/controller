//go:build integration

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/clock"
	"controller-v2/internal/events"
	"controller-v2/internal/models"
	natspkg "controller-v2/internal/nats"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/networkstate"
	"controller-v2/internal/testsupport"

	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	persistentServerAtomicityPluginID = "51000000-0000-0000-0000-000000000001"
	persistentServerAtomicityRecordID = "61000000-0000-0000-0000-000000000001"
)

func TestPersistentServerConfigConversionFailureRollsBackMutations(t *testing.T) {
	tests := []struct {
		name         string
		networkID    string
		method       string
		path         string
		eventAction  string
		body         string
		handler      func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
		assertStored func(*testing.T, testsupport.DBTX)
	}{
		{
			name:        "create",
			networkID:   "41000000-0000-0000-0000-000000000001",
			method:      http.MethodPost,
			path:        "/v0/persistent-servers",
			eventAction: "created",
			body: persistentServerAtomicityWriteBody(
				"conversion-failure-create",
				`,"plugins":[{"plugin_id":"`+persistentServerAtomicityPluginID+`","required":true}]`,
			),
			handler: (*HTTPNetworkScopedRequest).handleCreatePersistentServer,
			assertStored: func(t *testing.T, database testsupport.DBTX) {
				t.Helper()
				assertDatabaseCount(t, database,
					`SELECT count(*) FROM persistent_servers WHERE name = 'conversion-failure-create'`, 0)
				assertDatabaseCount(t, database,
					`SELECT count(*) FROM plugin_assignments`, 0)
			},
		},
		{
			name:        "update",
			networkID:   "41000000-0000-0000-0000-000000000002",
			method:      http.MethodPut,
			path:        "/v0/persistent-servers?persistent_server_id=" + persistentServerAtomicityRecordID,
			eventAction: "updated",
			body:        persistentServerAtomicityWriteBody("conversion-failure-update", ""),
			handler:     (*HTTPNetworkScopedRequest).handleUpdatePersistentServer,
			assertStored: func(t *testing.T, database testsupport.DBTX) {
				t.Helper()
				assertPersistentServerName(t, database, "unchanged-update")
			},
		},
		{
			name:        "patch",
			networkID:   "41000000-0000-0000-0000-000000000003",
			method:      http.MethodPatch,
			path:        "/v0/persistent-servers?persistent_server_id=" + persistentServerAtomicityRecordID,
			eventAction: "updated",
			body:        `{"name":"conversion-failure-patch"}`,
			handler:     (*HTTPNetworkScopedRequest).handlePatchPersistentServer,
			assertStored: func(t *testing.T, database testsupport.DBTX) {
				t.Helper()
				assertPersistentServerName(t, database, "unchanged-patch")
			},
		},
		{
			name:        "delete",
			networkID:   "41000000-0000-0000-0000-000000000004",
			method:      http.MethodDelete,
			path:        "/v0/persistent-servers?persistent_server_id=" + persistentServerAtomicityRecordID,
			eventAction: "deleted",
			handler:     (*HTTPNetworkScopedRequest).handleDeletePersistentServer,
			assertStored: func(t *testing.T, database testsupport.DBTX) {
				t.Helper()
				assertDatabaseCount(t, database,
					`SELECT count(*) FROM persistent_servers WHERE id = $1`,
					1,
					persistentServerAtomicityRecordID,
				)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, cleanup())
			})
			require.NoError(t, seedPersistentServerAtomicityFixture(
				t.Context(),
				database.DB(),
				test.networkID,
				test.name,
			))

			scoped := newPersistentServerAtomicityRequest(t, database, test.networkID)
			subscription := subscribePersistentServerAtomicityEvent(t, test.networkID, test.eventAction)

			first := exercisePersistentServerAtomicityHandler(scoped, test.method, test.path, test.body, test.handler)
			second := exercisePersistentServerAtomicityHandler(scoped, test.method, test.path, test.body, test.handler)

			assertNetworkHandlerJSON(t, first, http.StatusInternalServerError, map[string]any{"error": "Failed to convert persistent server config"})
			assertNetworkHandlerJSON(t, second, http.StatusInternalServerError, map[string]any{"error": "Failed to convert persistent server config"})
			test.assertStored(t, database.DB())
			assertNoPersistentServerAtomicityEvent(t, subscription)
		})
	}
}

func TestPersistentServerResponseConversionFailureRollsBackMutations(t *testing.T) {
	tests := []struct {
		name         string
		networkID    string
		method       string
		path         string
		eventAction  string
		body         string
		handler      func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
		assertStored func(*testing.T, testsupport.DBTX)
	}{
		{
			name:        "create",
			networkID:   "41000000-0000-0000-0000-000000000021",
			method:      http.MethodPost,
			path:        "/v0/persistent-servers",
			eventAction: "created",
			body: persistentServerAtomicityWriteBody(
				"response-conversion-failure-create",
				`,"plugins":[{"plugin_id":"`+persistentServerAtomicityPluginID+`","required":true}]`,
			),
			handler: (*HTTPNetworkScopedRequest).handleCreatePersistentServer,
			assertStored: func(t *testing.T, database testsupport.DBTX) {
				t.Helper()
				assertDatabaseCount(t, database,
					`SELECT count(*) FROM persistent_servers WHERE name = 'response-conversion-failure-create'`, 0)
				assertDatabaseCount(t, database, `SELECT count(*) FROM plugin_assignments`, 0)
			},
		},
		{
			name:        "update",
			networkID:   "41000000-0000-0000-0000-000000000022",
			method:      http.MethodPut,
			path:        "/v0/persistent-servers?persistent_server_id=" + persistentServerAtomicityRecordID,
			eventAction: "updated",
			body:        persistentServerAtomicityWriteBody("response-conversion-failure-update", ""),
			handler:     (*HTTPNetworkScopedRequest).handleUpdatePersistentServer,
			assertStored: func(t *testing.T, database testsupport.DBTX) {
				t.Helper()
				assertPersistentServerName(t, database, "unchanged-response-update")
			},
		},
		{
			name:        "patch",
			networkID:   "41000000-0000-0000-0000-000000000023",
			method:      http.MethodPatch,
			path:        "/v0/persistent-servers?persistent_server_id=" + persistentServerAtomicityRecordID,
			eventAction: "updated",
			body:        `{"name":"response-conversion-failure-patch"}`,
			handler:     (*HTTPNetworkScopedRequest).handlePatchPersistentServer,
			assertStored: func(t *testing.T, database testsupport.DBTX) {
				t.Helper()
				assertPersistentServerName(t, database, "unchanged-response-patch")
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, cleanup())
			})
			require.NoError(t, seedPersistentServerAtomicityFixture(
				t.Context(),
				database.DB(),
				test.networkID,
				"response-"+test.name,
			))

			scoped := newPersistentServerAtomicityRequest(t, database, test.networkID)
			subscription := subscribePersistentServerAtomicityEvent(t, test.networkID, test.eventAction)

			response := exercisePersistentServerAtomicityHandler(
				scoped,
				test.method,
				test.path,
				test.body,
				test.handler,
			)

			assertNetworkHandlerJSON(t, response, http.StatusInternalServerError, map[string]any{"error": "Failed to decode persistent server"})
			test.assertStored(t, database.DB())
			assertNoPersistentServerAtomicityEvent(t, subscription)
		})
	}
}

func TestPersistentServerMetricsFailureDoesNotProduceACommittedFailedWrite(t *testing.T) {
	backendErr := errors.New("valkey unavailable")
	tests := []struct {
		name        string
		networkID   string
		method      string
		body        string
		wantOldName string
		handler     func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	}{
		{
			name:        "update",
			networkID:   "41000000-0000-0000-0000-000000000012",
			method:      http.MethodPut,
			body:        persistentServerAtomicityWriteBody("metrics-failure-update", ""),
			wantOldName: "unchanged-update",
			handler:     (*HTTPNetworkScopedRequest).handleUpdatePersistentServer,
		},
		{
			name:        "patch",
			networkID:   "41000000-0000-0000-0000-000000000013",
			method:      http.MethodPatch,
			body:        `{"name":"metrics-failure-patch"}`,
			wantOldName: "unchanged-patch",
			handler:     (*HTTPNetworkScopedRequest).handlePatchPersistentServer,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, cleanup())
			})
			require.NoError(t, seedPersistentServerAtomicityFixture(
				t.Context(),
				database.DB(),
				test.networkID,
				test.name,
			))

			scoped := newPersistentServerAtomicityRequest(t, database, test.networkID)
			scoped.metricsStore = failingWebMetricsStore{err: backendErr}
			subscription := subscribePersistentServerAtomicityEvent(t, test.networkID, "updated")

			response := exercisePersistentServerAtomicityHandler(
				scoped,
				test.method,
				"/v0/persistent-servers?persistent_server_id="+persistentServerAtomicityRecordID,
				test.body,
				test.handler,
			)

			assertNetworkHandlerJSON(t, response, http.StatusInternalServerError, map[string]any{"error": "Failed to retrieve persistent server player count"})
			assertPersistentServerName(t, database.DB(), test.wantOldName)
			assertNoPersistentServerAtomicityEvent(t, subscription)
		})
	}
}

func TestCreatePersistentServerMetricsFailureDoesNotReportCommittedWriteAsFailed(t *testing.T) {
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, cleanup())
	})
	const networkID = "41000000-0000-0000-0000-000000000014"
	require.NoError(t, seedPersistentServerAtomicityFixture(
		t.Context(),
		database.DB(),
		networkID,
		"create",
	))

	scoped := newPersistentServerAtomicityRequest(t, database, networkID)
	scoped.metricsStore = failingWebMetricsStore{err: errors.New("valkey unavailable")}
	subscription := subscribePersistentServerAtomicityEvent(t, networkID, "created")

	response := exercisePersistentServerAtomicityHandler(
		scoped,
		http.MethodPost,
		"/v0/persistent-servers",
		persistentServerAtomicityWriteBody("metrics-failure-create", ""),
		(*HTTPNetworkScopedRequest).handleCreatePersistentServer,
	)

	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	var created models.CreatePersistentServerResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
	assert.Zero(t, created.PlayerCount)
	assertDatabaseCount(
		t,
		database.DB(),
		`SELECT count(*) FROM persistent_servers WHERE name = 'metrics-failure-create'`,
		1,
	)
	require.NoError(t, webIntegrationEnvironment.NATS().Flush())
	_, err = subscription.NextMsg(time.Second)
	require.NoError(t, err, "committed create publishes its event")
}

func persistentServerAtomicityWriteBody(name, extra string) string {
	return `{
		"name":"` + name + `",
		"type":"SERVER",
		"min_memory":512,
		"max_memory":1024,
		"max_players":20,
		"priority":1,
		"tags":[],
		"properties":{},
		"workflows":{"when":{"start":[],"stop":[]},"manual":[]},
		"source":{"type":"image","image":"example/server"},
		"active":true` + extra + `
	}`
}

func seedPersistentServerAtomicityFixture(
	ctx context.Context,
	database testsupport.DBTX,
	networkID string,
	testName string,
) error {
	statements := []struct {
		query string
		args  []any
	}{
		{
			query: `INSERT INTO mc_networks (id, name) VALUES ($1, 'persistent-server-atomicity-' || $2)`,
			args:  []any{networkID, testName},
		},
		{
			query: `INSERT INTO plugins (id, mc_network_id, name, source_type, source_value)
			 VALUES ('` + persistentServerAtomicityPluginID + `', $1, 'atomicity-plugin', 'url', 'https://example.test/plugin.jar')`,
			args: []any{networkID},
		},
		{
			query: `CREATE FUNCTION corrupt_persistent_server_conversions() RETURNS trigger AS $$
		 BEGIN
		   IF NEW.name LIKE 'conversion-failure-%' THEN
		     NEW.workflows_config := '"invalid-workflows"'::jsonb;
		   END IF;
		   IF NEW.name LIKE 'response-conversion-failure-%' THEN
		     NEW.properties := '[]'::jsonb;
		   END IF;
		   RETURN NEW;
		 END;
		 $$ LANGUAGE plpgsql`,
		},
		{
			query: `CREATE TRIGGER corrupt_persistent_server_conversions
			 BEFORE INSERT OR UPDATE ON persistent_servers
			 FOR EACH ROW EXECUTE FUNCTION corrupt_persistent_server_conversions()`,
		},
	}
	for index, statement := range statements {
		if _, err := database.Exec(ctx, statement.query, statement.args...); err != nil {
			return fmt.Errorf("seed persistent-server atomicity fixture statement %d: %w", index, err)
		}
	}

	if testName == "create" || testName == "response-create" {
		return nil
	}
	name := "unchanged-" + testName
	if testName == "delete" {
		name = "conversion-failure-delete"
	}
	_, err := database.Exec(ctx, `
		INSERT INTO persistent_servers (
			id, mc_network_id, name, type, min_memory, max_memory, max_players,
			priority, tags, properties, workflows_config, source_type, image, active
		) VALUES (
			$1, $2, $3, 'SERVER', 512, 1024, 20,
			1, '{}', '{}', '{}', 'image', 'example/server', true
		)`,
		persistentServerAtomicityRecordID,
		networkID,
		name,
	)
	if err != nil {
		return fmt.Errorf("seed persistent server: %w", err)
	}
	return nil
}

func newPersistentServerAtomicityRequest(
	t *testing.T,
	database *testsupport.Database,
	networkID string,
) *HTTPNetworkScopedRequest {
	t.Helper()

	scope, err := networkscope.NewFactory(database.Pool(), nil).ForNetwork(networkID)
	require.NoError(t, err)
	store := cache.NewMemoryStore(time.Minute, 20)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})
	natsManager := natspkg.NewConnectionManager(webIntegrationEnvironment.NATS())
	return &HTTPNetworkScopedRequest{
		networkID:  networkID,
		scope:      scope,
		queries:    scope.Queries(),
		txBeginner: database.Pool(),
		publisher: events.NewEventPublisher(
			natsManager,
			cache.NewMetricsStore(store, time.Minute),
			networkstate.NewPrimaryCommitReporter(database.Pool(), natsManager),
		),
		metricsStore: cache.NewMetricsStore(store, time.Minute),
		clock:        clock.NewFixed(time.Date(2032, time.January, 2, 3, 4, 5, 0, time.UTC)),
		// Audited writes need an identifiable caller. The key needn't exist.
		authResult: AuthResult{AuthMethod: "password", APIKeyID: persistentServerAtomicityAPIKeyID},
	}
}

const persistentServerAtomicityAPIKeyID = "50000000-0000-0000-0000-000000000002"

func subscribePersistentServerAtomicityEvent(
	t *testing.T,
	networkID string,
	action string,
) *natsgo.Subscription {
	t.Helper()

	subject := networkID + ".event.persistent-server." + action
	subscription, err := webIntegrationEnvironment.NATS().SubscribeSync(subject)
	require.NoError(t, err)
	require.NoError(t, webIntegrationEnvironment.NATS().Flush())
	t.Cleanup(func() {
		require.NoError(t, subscription.Unsubscribe())
	})
	return subscription
}

func exercisePersistentServerAtomicityHandler(
	scoped *HTTPNetworkScopedRequest,
	method string,
	path string,
	body string,
	handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request),
) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler(scoped, recorder, request)
	return recorder
}

func assertPersistentServerName(t *testing.T, database testsupport.DBTX, want string) {
	t.Helper()

	var got string
	require.NoError(t, database.QueryRow(t.Context(),
		`SELECT name FROM persistent_servers WHERE id = $1`,
		persistentServerAtomicityRecordID,
	).Scan(&got))
	assert.Equal(t, want, got)
}

func assertDatabaseCount(
	t *testing.T,
	database testsupport.DBTX,
	query string,
	want int,
	args ...any,
) {
	t.Helper()

	var got int
	require.NoError(t, database.QueryRow(t.Context(), query, args...).Scan(&got))
	assert.Equal(t, want, got)
}

func assertNoPersistentServerAtomicityEvent(t *testing.T, subscription *natsgo.Subscription) {
	t.Helper()

	_, err := subscription.NextMsg(100 * time.Millisecond)
	assert.True(t, errors.Is(err, natsgo.ErrTimeout), "unexpected persistent-server state-change event: %v", err)
}
