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
	"sync"
	"testing"
	"time"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"controller-v2/internal/auth"
	"controller-v2/internal/cache"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/models"
	natspkg "controller-v2/internal/nats"
	"controller-v2/internal/networkpassword"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/networkstate"
	"controller-v2/internal/testsupport"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const (
	createPersistentServerContractNetworkID          = "12000000-0000-0000-0000-000000000001"
	createPersistentServerContractPassword           = "create-persistent-server-password"
	createPersistentServerContractServerhostID       = "42000000-0000-0000-0000-000000000001"
	createPersistentServerContractBlueprintID        = "32000000-0000-0000-0000-000000000001"
	createPersistentServerContractDirectPluginID     = "52000000-0000-0000-0000-000000000001"
	createPersistentServerContractDuplicatePluginID  = "52000000-0000-0000-0000-000000000002"
	createPersistentServerContractCollectionPluginID = "52000000-0000-0000-0000-000000000003"
	createPersistentServerContractCollectionID       = "62000000-0000-0000-0000-000000000001"
)

type createPersistentServerPluginContract struct {
	name        string
	sourceType  string
	sourceValue string
	version     string
	required    bool
}

type createPersistentServerCommitGate struct {
	started     chan struct{}
	release     chan struct{}
	startedOnce sync.Once
	releaseOnce sync.Once
}

type createPersistentServerGatedBeginner struct {
	beginner networkTransactionBeginner
	gate     *createPersistentServerCommitGate
}

type createPersistentServerGatedTx struct {
	pgx.Tx
	gate *createPersistentServerCommitGate
}

type createPersistentServerCommitErrorBeginner struct {
	beginner  networkTransactionBeginner
	commitErr error
	tx        *createPersistentServerCommitErrorTx
}

type createPersistentServerCommitErrorTx struct {
	pgx.Tx
	commitErr     error
	commitCalls   int
	rollbackCalls int
	rollbackErr   error
}

type createPersistentServerRouteResult struct {
	response <-chan *httptest.ResponseRecorder
	done     <-chan struct{}
}

func TestCreatePersistentServerHTTPContract(t *testing.T) {
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, cleanup())
	})
	require.NoError(t, seedCreatePersistentServerContract(t.Context(), database.DB()))

	subscription := subscribeCreatePersistentServerContractEvent(t)
	commitGate := newCreatePersistentServerCommitGate(t)
	handler, eventPublisherConnection := newCreatePersistentServerContractHandler(
		t,
		database,
		&createPersistentServerGatedBeginner{
			beginner: database.Pool(),
			gate:     commitGate,
		},
	)
	requestBody := createPersistentServerContractRequest()
	responseResult := startCreatePersistentServerContractRoute(t, handler, requestBody)
	t.Cleanup(func() {
		commitGate.releaseCommit()
		responseResult.awaitCompletion(t)
	})

	commitGate.awaitCommit(t)
	flushCreatePersistentServerContractEvents(t, eventPublisherConnection)
	assertNoCreatePersistentServerContractEvent(t, subscription)

	commitGate.releaseCommit()
	response := responseResult.awaitResponse(t)
	flushCreatePersistentServerContractEvents(t, eventPublisherConnection)

	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	require.Equal(t, "application/json", response.Header().Get("Content-Type"))

	var created models.CreatePersistentServerResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
	require.NoError(t, uuid.Validate(created.PersistentServerID))

	persistentServerID := pgtype.UUID{}
	require.NoError(t, persistentServerID.Scan(created.PersistentServerID))
	queries := db.New(database.Pool())
	persisted, err := queries.GetPersistentServerByUniqueId(t.Context(), persistentServerID)
	require.NoError(t, err, "the handler-owned transaction is committed before the response")

	assertCreatePersistentServerResponse(t, requestBody, created, persisted)
	wantPlugins := createPersistentServerPluginContracts()
	assertCreatePersistentServerPluginAssignments(
		t,
		database.DB(),
		persistentServerID,
		wantPlugins,
	)
	assertCreatePersistentServerCollectionAssignment(t, database.DB(), persistentServerID)
	assertCreatePersistentServerCreatedEvent(
		t,
		subscription,
		created.PersistentServerID,
		requestBody,
		wantPlugins,
	)
}

func TestCreatePersistentServerCommitFailureRollsBackWithoutPublishing(t *testing.T) {
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, cleanup())
	})
	require.NoError(t, seedCreatePersistentServerContract(t.Context(), database.DB()))

	subscription := subscribeCreatePersistentServerContractEvent(t)
	commitErr := errors.New("persistent-server commit unavailable")
	commitErrorBeginner := &createPersistentServerCommitErrorBeginner{
		beginner:  database.Pool(),
		commitErr: commitErr,
	}
	handler, eventPublisherConnection := newCreatePersistentServerContractHandler(
		t,
		database,
		commitErrorBeginner,
	)
	requestBody := createPersistentServerContractRequest()
	responseResult := startCreatePersistentServerContractRoute(t, handler, requestBody)
	t.Cleanup(func() {
		responseResult.awaitCompletion(t)
	})

	response := responseResult.awaitResponse(t)
	responseResult.awaitCompletion(t)
	flushCreatePersistentServerContractEvents(t, eventPublisherConnection)

	require.Equal(t, http.StatusInternalServerError, response.Code)
	require.Equal(t, "application/json", response.Header().Get("Content-Type"))
	var errorResponse models.ErrorResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &errorResponse))
	assert.Equal(t, "Failed to create persistent server", errorResponse.Error)

	require.NotNil(t, commitErrorBeginner.tx)
	assert.Equal(t, 1, commitErrorBeginner.tx.commitCalls)
	assert.Equal(t, 1, commitErrorBeginner.tx.rollbackCalls)
	require.NoError(t, commitErrorBeginner.tx.rollbackErr)
	assertDatabaseCount(
		t,
		database.DB(),
		`SELECT count(*) FROM persistent_servers WHERE name = $1`,
		0,
		requestBody.Name,
	)
	assertDatabaseCount(t, database.DB(), `SELECT count(*) FROM plugin_assignments`, 0)
	assertNoCreatePersistentServerContractEvent(t, subscription)
}

func newCreatePersistentServerCommitGate(t *testing.T) *createPersistentServerCommitGate {
	t.Helper()

	gate := &createPersistentServerCommitGate{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	t.Cleanup(gate.releaseCommit)
	return gate
}

func (g *createPersistentServerCommitGate) awaitCommit(t *testing.T) {
	t.Helper()

	select {
	case <-g.started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for persistent-server transaction commit")
	}
}

func (g *createPersistentServerCommitGate) releaseCommit() {
	g.releaseOnce.Do(func() {
		close(g.release)
	})
}

func (b *createPersistentServerGatedBeginner) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := b.beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &createPersistentServerGatedTx{Tx: tx, gate: b.gate}, nil
}

func (tx *createPersistentServerGatedTx) Commit(ctx context.Context) error {
	tx.gate.startedOnce.Do(func() {
		close(tx.gate.started)
	})
	select {
	case <-tx.gate.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return tx.Tx.Commit(ctx)
}

func (b *createPersistentServerCommitErrorBeginner) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := b.beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	b.tx = &createPersistentServerCommitErrorTx{
		Tx:        tx,
		commitErr: b.commitErr,
	}
	return b.tx, nil
}

func (tx *createPersistentServerCommitErrorTx) Commit(context.Context) error {
	tx.commitCalls++
	return tx.commitErr
}

func (tx *createPersistentServerCommitErrorTx) Rollback(ctx context.Context) error {
	tx.rollbackCalls++
	tx.rollbackErr = tx.Tx.Rollback(ctx)
	return tx.rollbackErr
}

func seedCreatePersistentServerContract(ctx context.Context, database testsupport.DBTX) error {
	statements := []struct {
		name string
		sql  string
		args []any
	}{
		{
			name: "network",
			sql: `INSERT INTO mc_networks (id, name)
				VALUES ($1, 'create-persistent-server-contract')`,
			args: []any{createPersistentServerContractNetworkID},
		},
		{
			name: "network password",
			sql: `INSERT INTO mc_network_passwords (mc_network_id, password_hash, password_sha256, name, active)
				VALUES ($1, '', $2, 'primary', true)`,
			args: []any{createPersistentServerContractNetworkID, networkpassword.Hash(createPersistentServerContractPassword)},
		},
		{
			name: "serverhost",
			sql: `INSERT INTO serverhosts (
					id, mc_network_id, host_name, maximum_memory, serverhost_gateway_slug
				) VALUES ($1, $2, 'create-contract-host', 16384, 'create-contract-host')`,
			args: []any{
				createPersistentServerContractServerhostID,
				createPersistentServerContractNetworkID,
			},
		},
		{
			name: "blueprint",
			sql: `INSERT INTO blueprints (
					id, mc_network_id, name, configurator, minecraft_version, server_url,
					server_software, software_version, runtime_config, workflow_steps
				) VALUES (
					$1, $2, 'create-contract-blueprint', 'builtin', '1.21.5',
					'https://example.test/server.jar', 'paper', '1.21.5-42',
					'{"type":"JAVA","with":{"java_version":"21"}}',
					ARRAY['download', 'configure']
				)`,
			args: []any{
				createPersistentServerContractBlueprintID,
				createPersistentServerContractNetworkID,
			},
		},
		{
			name: "plugins",
			sql: `INSERT INTO plugins (id, mc_network_id, name, source_type, source_value)
				VALUES
					($1, $4, 'direct-plugin', 'URL', 'https://example.test/direct.jar'),
					($2, $4, 'duplicate-plugin', 'MODRINTH', 'duplicate-project'),
					($3, $4, 'collection-plugin', 'HANGAR', 'collection-project')`,
			args: []any{
				createPersistentServerContractDirectPluginID,
				createPersistentServerContractDuplicatePluginID,
				createPersistentServerContractCollectionPluginID,
				createPersistentServerContractNetworkID,
			},
		},
		{
			name: "plugin collection",
			sql: `INSERT INTO plugin_collections (id, mc_network_id, name)
				VALUES ($1, $2, 'create-contract-collection')`,
			args: []any{
				createPersistentServerContractCollectionID,
				createPersistentServerContractNetworkID,
			},
		},
		{
			name: "plugin collection members",
			sql: `INSERT INTO plugin_collection_plugins (
					mc_network_id, plugin_collection_id, plugin_id, version, required
				) VALUES
					($1, $2, $3, 'collection-duplicate', false),
					($1, $2, $4, 'collection-only', true)`,
			args: []any{
				createPersistentServerContractNetworkID,
				createPersistentServerContractCollectionID,
				createPersistentServerContractDuplicatePluginID,
				createPersistentServerContractCollectionPluginID,
			},
		},
	}

	for _, statement := range statements {
		if _, err := database.Exec(ctx, statement.sql, statement.args...); err != nil {
			return fmt.Errorf("seed create persistent-server contract %s: %w", statement.name, err)
		}
	}
	return nil
}

func newCreatePersistentServerContractHandler(
	t *testing.T,
	database *testsupport.Database,
	txBeginner networkTransactionBeginner,
) (http.Handler, *natsgo.Conn) {
	t.Helper()

	store := cache.NewMemoryStore(time.Minute, 20)
	t.Cleanup(func() {
		require.NoError(t, store.Close())
	})
	metricsStore := cache.NewMetricsStore(store, time.Minute)

	publisherConnection, err := natsgo.Connect(webIntegrationEnvironment.NATSURL())
	require.NoError(t, err)
	natsManager := natspkg.NewConnectionManager(publisherConnection)
	t.Cleanup(natsManager.Close)

	pool := database.Pool()
	server := &HTTPServer{
		dbPool:               pool,
		txBeginner:           txBeginner,
		scopeFactory:         networkscope.NewFactory(pool, nil),
		publisher:            events.NewEventPublisher(natsManager, metricsStore, networkstate.NewPrimaryCommitReporter(pool, natsManager)),
		networkAuthenticator: auth.NewNetworkCredentialAuthenticator(db.New(pool), nil, nil),
		metricsStore:         metricsStore,
		commitReporter:       networkstate.NewPrimaryCommitReporter(pool, natsManager),
		clock:                clock.NewFixed(time.Date(2033, time.April, 5, 6, 7, 8, 0, time.UTC)),
	}
	route := scopedRoute{
		pattern:    "POST /v0/persistent-servers",
		operation:  "create_persistent_server",
		permission: scopedPermission(auth.ResourcePersistentServers, auth.ActionWrite),
		handler:    (*HTTPNetworkScopedRequest).handleCreatePersistentServer,
	}
	mux := http.NewServeMux()
	registerScopedRoutes(mux, []scopedRoute{route}, server.networkScoped)
	return mux, publisherConnection
}

func createPersistentServerContractRequest() models.CreatePersistentServerRequest {
	serverhostID := createPersistentServerContractServerhostID
	blueprintID := createPersistentServerContractBlueprintID
	directPluginID := createPersistentServerContractDirectPluginID
	duplicatePluginID := createPersistentServerContractDuplicatePluginID
	directVersion := "direct-only"
	duplicateVersion := "direct-wins"

	return models.CreatePersistentServerRequest{
		Name:       "create-contract-persistent",
		Type:       "SERVER",
		MinMemory:  1024,
		MaxMemory:  4096,
		MaxPlayers: 48,
		Priority:   17,
		Tags:       []string{"contract", "survival"},
		Properties: map[string]interface{}{
			"motd":     "Create contract",
			"hardcore": true,
			"nested":   map[string]interface{}{"limit": 3},
		},
		ServerhostID: &serverhostID,
		Workflows: models.WorkflowsConfig{
			When: models.WorkflowWhen{
				Start: []string{"prepare", "announce"},
				Stop:  []string{"archive"},
			},
			Manual: []string{"backup"},
		},
		Source: models.SourceConfig{
			Type:      "blueprint",
			Blueprint: &blueprintID,
		},
		Plugins: []models.PluginReferenceInput{
			{
				PluginID: &directPluginID,
				Version:  &directVersion,
				Required: false,
			},
			{
				PluginID: &duplicatePluginID,
				Version:  &duplicateVersion,
				Required: true,
			},
		},
		PluginCollectionIDs: []string{createPersistentServerContractCollectionID},
		Active:              true,
	}
}

func startCreatePersistentServerContractRoute(
	t *testing.T,
	handler http.Handler,
	body models.CreatePersistentServerRequest,
) *createPersistentServerRouteResult {
	t.Helper()

	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	request := httptest.NewRequest(
		http.MethodPost,
		"/v0/persistent-servers",
		bytes.NewReader(encoded),
	)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Network-ID", createPersistentServerContractNetworkID)
	request.Header.Set("X-Network-Credential", createPersistentServerContractPassword)
	response := httptest.NewRecorder()
	result := make(chan *httptest.ResponseRecorder, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(response, request)
		result <- response
	}()
	return &createPersistentServerRouteResult{
		response: result,
		done:     done,
	}
}

func (r *createPersistentServerRouteResult) awaitResponse(
	t *testing.T,
) *httptest.ResponseRecorder {
	t.Helper()

	select {
	case response := <-r.response:
		return response
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for create persistent-server response")
		return nil
	}
}

func (r *createPersistentServerRouteResult) awaitCompletion(t *testing.T) {
	t.Helper()

	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for create persistent-server handler cleanup")
	}
}

func assertCreatePersistentServerResponse(
	t *testing.T,
	request models.CreatePersistentServerRequest,
	response models.CreatePersistentServerResponse,
	persisted db.PersistentServer,
) {
	t.Helper()

	assert.Equal(t, createPersistentServerContractNetworkID, persisted.McNetworkID.String())
	assert.Equal(t, request.Name, persisted.Name)
	assert.Equal(t, request.Type, persisted.Type)
	assert.Equal(t, int32(request.MinMemory), persisted.MinMemory)
	assert.Equal(t, int32(request.MaxMemory), persisted.MaxMemory)
	assert.Equal(t, int32(request.MaxPlayers), persisted.MaxPlayers)
	assert.Equal(t, int32(request.Priority), persisted.Priority)
	assert.Equal(t, request.Tags, persisted.Tags)
	assert.Equal(t, createPersistentServerContractServerhostID, persisted.ServerhostID.String())
	assert.Equal(t, "blueprint", persisted.SourceType)
	assert.Equal(t, createPersistentServerContractBlueprintID, persisted.BlueprintID.String())
	assert.False(t, persisted.Image.Valid)
	assert.True(t, persisted.Active)
	assertJSONContractEqual(t, request.Properties, json.RawMessage(persisted.Properties))
	assertJSONContractEqual(t, request.Workflows, json.RawMessage(persisted.WorkflowsConfig))

	assert.Equal(t, persisted.ID.String(), response.PersistentServerID)
	assert.Equal(t, request.Name, response.Name)
	assert.Equal(t, request.Type, response.Type)
	assert.Equal(t, request.MinMemory, response.MinMemory)
	assert.Equal(t, request.MaxMemory, response.MaxMemory)
	assert.Equal(t, request.MaxPlayers, response.MaxPlayers)
	assert.Equal(t, request.Priority, response.Priority)
	assert.Equal(t, request.Tags, response.Tags)
	assertJSONContractEqual(t, request.Properties, response.Properties)
	assert.Equal(t, request.ServerhostID, response.ServerhostID)
	assert.Equal(t, request.Workflows, response.Workflows)
	assert.Equal(t, request.Source, response.Source)
	assert.Equal(t, 0, response.PlayerCount)
	assert.True(t, response.Active)
	assert.Equal(t, formatTimestamptz(persisted.CreatedAt), response.CreatedAt)
	assert.Equal(t, formatTimestamptz(persisted.UpdatedAt), response.UpdatedAt)
	assert.NotEmpty(t, response.CreatedAt)
	assert.NotEmpty(t, response.UpdatedAt)
}

func createPersistentServerPluginContracts() map[string]createPersistentServerPluginContract {
	return map[string]createPersistentServerPluginContract{
		createPersistentServerContractDirectPluginID: {
			name:        "direct-plugin",
			sourceType:  "URL",
			sourceValue: "https://example.test/direct.jar",
			version:     "direct-only",
			required:    false,
		},
		createPersistentServerContractDuplicatePluginID: {
			name:        "duplicate-plugin",
			sourceType:  "MODRINTH",
			sourceValue: "duplicate-project",
			version:     "direct-wins",
			required:    true,
		},
		createPersistentServerContractCollectionPluginID: {
			name:        "collection-plugin",
			sourceType:  "HANGAR",
			sourceValue: "collection-project",
			version:     "collection-only",
			required:    true,
		},
	}
}

func assertCreatePersistentServerPluginAssignments(
	t *testing.T,
	database testsupport.DBTX,
	persistentServerID pgtype.UUID,
	want map[string]createPersistentServerPluginContract,
) {
	t.Helper()

	rows, err := db.New(database).GetPluginAssignmentsWithPluginDetailsForPersistentServer(
		t.Context(),
		persistentServerID,
	)
	require.NoError(t, err)
	require.Len(t, rows, len(want))

	got := make(map[string]createPersistentServerPluginContract, len(rows))
	for _, row := range rows {
		assert.Equal(t, createPersistentServerContractNetworkID, row.McNetworkID.String())
		assert.Equal(t, persistentServerID, row.PersistentServerID)
		assert.False(t, row.ServerGroupID.Valid)
		got[row.PluginID.String()] = createPersistentServerPluginContract{
			name:        row.PluginName,
			sourceType:  row.SourceType,
			sourceValue: row.SourceValue,
			version:     optionalTextContractValue(row.Version),
			required:    row.Required,
		}
	}
	assert.Equal(t, want, got)
}

func assertCreatePersistentServerCollectionAssignment(
	t *testing.T,
	database testsupport.DBTX,
	persistentServerID pgtype.UUID,
) {
	t.Helper()

	networkID := pgtype.UUID{}
	require.NoError(t, networkID.Scan(createPersistentServerContractNetworkID))
	rows, err := db.New(database).GetPluginCollectionAssignmentsForPersistentServerByNetwork(
		t.Context(),
		db.GetPluginCollectionAssignmentsForPersistentServerByNetworkParams{
			PersistentServerID: persistentServerID,
			McNetworkID:        networkID,
		},
	)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, createPersistentServerContractCollectionID, rows[0].PluginCollectionID.String())
	assert.Equal(t, persistentServerID, rows[0].PersistentServerID)
	assert.False(t, rows[0].ServerGroupID.Valid)
	assert.Equal(t, "create-contract-collection", rows[0].PluginCollectionName)
}

func subscribeCreatePersistentServerContractEvent(t *testing.T) *natsgo.Subscription {
	t.Helper()

	subscription, err := webIntegrationEnvironment.NATS().SubscribeSync(
		createPersistentServerContractNetworkID + ".event.persistent-server.created",
	)
	require.NoError(t, err)
	require.NoError(t, webIntegrationEnvironment.NATS().Flush())
	t.Cleanup(func() {
		require.NoError(t, subscription.Unsubscribe())
	})
	return subscription
}

func assertCreatePersistentServerCreatedEvent(
	t *testing.T,
	subscription *natsgo.Subscription,
	persistentServerID string,
	request models.CreatePersistentServerRequest,
	wantPlugins map[string]createPersistentServerPluginContract,
) {
	t.Helper()

	pendingMessages, _, err := subscription.Pending()
	require.NoError(t, err)
	require.Equal(t, 1, pendingMessages, "create publishes exactly one persistent-server event")

	message, err := subscription.NextMsg(time.Second)
	require.NoError(t, err)
	var event pb.PersistentServerCreatedEvent
	require.NoError(t, proto.Unmarshal(message.Data, &event))

	assert.Equal(t, createPersistentServerContractNetworkID, event.GetNetworkId())
	assert.Equal(t, persistentServerID, event.GetPersistentServerId())
	assert.Positive(t, event.GetTimestamp())

	config := event.GetConfig()
	require.NotNil(t, config)
	assert.Equal(t, createPersistentServerContractServerhostID, config.GetDeploymentHost())
	base := config.GetBaseConfig()
	require.NotNil(t, base)
	assert.Equal(t, request.Name, base.GetName())
	assert.Equal(t, pb.ServerType_SERVER_TYPE_SERVER, base.GetType())
	assert.Equal(t, int32(request.MinMemory), base.GetMinMemory())
	assert.Equal(t, int32(request.MaxMemory), base.GetMaxMemory())
	assert.Equal(t, int32(request.MaxPlayers), base.GetMaxPlayers())
	assert.Equal(t, int32(request.Priority), base.GetPriority())
	assert.Equal(t, request.Tags, base.GetTags())
	assert.Equal(t, map[string]string{
		"hardcore": "true",
		"motd":     "Create contract",
		"nested":   `{"limit":3}`,
	}, base.GetProperties())
	assert.Equal(t, request.Workflows.When.Start, base.GetWorkflows().GetWhen().GetStart())
	assert.Equal(t, request.Workflows.When.Stop, base.GetWorkflows().GetWhen().GetStop())
	assert.Equal(t, request.Workflows.Manual, base.GetWorkflows().GetManual())
	assert.True(t, base.GetActive())

	source := base.GetSourceConfig()
	require.NotNil(t, source)
	assert.Equal(t, pb.SourceType_SOURCE_TYPE_BLUEPRINT, source.GetSourceType())
	blueprint := source.GetBlueprint()
	require.NotNil(t, blueprint)
	assert.Equal(t, createPersistentServerContractBlueprintID, blueprint.GetBlueprintId())
	assert.Equal(t, "create-contract-blueprint", blueprint.GetName())
	assert.Equal(t, "builtin", blueprint.GetConfigurator())
	assert.Equal(t, "1.21.5", blueprint.GetMinecraftVersion())
	assert.Equal(t, "https://example.test/server.jar", blueprint.GetServerUrl())
	assert.Equal(t, "paper", blueprint.GetServerSoftware())
	assert.Equal(t, "1.21.5-42", blueprint.GetSoftwareVersion())
	assert.Equal(t, pb.RuntimeType_RUNTIME_TYPE_JAVA, blueprint.GetRuntime().GetType())
	assert.Equal(t, map[string]string{"java_version": "21"}, blueprint.GetRuntime().GetWith())
	assert.Equal(t, []string{"download", "configure"}, blueprint.GetWorkflowSteps())

	gotPlugins := make(map[string]createPersistentServerPluginContract, len(base.GetPlugins()))
	for _, plugin := range base.GetPlugins() {
		gotPlugins[plugin.GetId()] = createPersistentServerPluginContract{
			name:        plugin.GetName(),
			sourceType:  plugin.GetSourceType(),
			sourceValue: plugin.GetSourceValue(),
			version:     plugin.GetVersion(),
			required:    plugin.GetRequired(),
		}
	}
	assert.Equal(t, wantPlugins, gotPlugins)
}

func assertNoCreatePersistentServerContractEvent(
	t *testing.T,
	subscription *natsgo.Subscription,
) {
	t.Helper()

	_, err := subscription.NextMsg(100 * time.Millisecond)
	require.ErrorIs(t, err, natsgo.ErrTimeout, "unexpected persistent-server created event")
}

func flushCreatePersistentServerContractEvents(t *testing.T, publisherConnection *natsgo.Conn) {
	t.Helper()

	require.NoError(t, publisherConnection.Flush(), "flush the handler's published events")
	require.NoError(t, webIntegrationEnvironment.NATS().Flush(), "receive all published contract events")
}

func assertJSONContractEqual(t *testing.T, want any, got any) {
	t.Helper()

	wantJSON, err := json.Marshal(want)
	require.NoError(t, err)
	gotJSON, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, string(wantJSON), string(gotJSON))
}

func optionalTextContractValue(value pgtype.Text) string {
	if !value.Valid {
		return ""
	}
	return value.String
}
