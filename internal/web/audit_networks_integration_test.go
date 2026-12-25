//go:build integration

package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/networkpassword"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

const (
	networkAuditIntegrationNetworkID = "75000000-0000-0000-0000-000000000001"
	networkAuditIntegrationKeyID     = "75000000-0000-0000-0000-0000000000a1"
	networkAuditIntegrationKeyName   = "CI deploy"
	// networkAuditIntegrationPassword authenticates as the seeded API key. It
	// must never be recorded.
	networkAuditIntegrationPassword = "network-audit-sentinel-password-3f9a"
)

// fixedAuditIDGenerator generates real names and passwords, and audit event
// IDs that are all id.
type fixedAuditIDGenerator struct {
	IDGenerator
	id string
}

func (g fixedAuditIDGenerator) UUIDv7() (string, error) {
	return g.id, nil
}

// networkAuditIntegration is a server on a test transaction with a seeded
// network whose API key authenticates the requests.
type networkAuditIntegration struct {
	t        *testing.T
	database testsupport.DBTX
	server   *HTTPServer
	queries  dbscope.NetworkQueries
	now      time.Time
}

func newNetworkAuditIntegration(t *testing.T, database testsupport.DBTX) *networkAuditIntegration {
	t.Helper()
	_, err := database.Exec(t.Context(), `INSERT INTO mc_networks (id, name) VALUES ($1, 'lobby-network')`,
		networkAuditIntegrationNetworkID)
	require.NoError(t, err)
	_, err = database.Exec(t.Context(), `INSERT INTO mc_network_passwords (id, mc_network_id, password_hash, password_sha256, name)
		VALUES ($1, $2, '', $3, $4)`,
		networkAuditIntegrationKeyID, networkAuditIntegrationNetworkID, networkpassword.Hash(networkAuditIntegrationPassword), networkAuditIntegrationKeyName)
	require.NoError(t, err)

	txBeginner, ok := database.(networkTransactionBeginner)
	require.True(t, ok, "integration database does not support nested transactions")
	factory := networkscope.NewFactory(database, nil)
	scope, err := factory.ForNetwork(networkAuditIntegrationNetworkID)
	require.NoError(t, err)
	queries := db.New(database)
	integration := &networkAuditIntegration{
		t:        t,
		database: database,
		server: &HTTPServer{
			txBeginner:           txBeginner,
			scopeFactory:         factory,
			database:             HTTPServerDatabaseDependencies{NetworkReader: queries, PasswordReader: queries},
			networkAuthenticator: auth.NewNetworkCredentialAuthenticator(queries, nil, nil),
			idGenerator:          defaultIDGenerator(),
		},
		queries: scope.Queries(),
		now:     time.Now(),
	}
	integration.tick()
	return integration
}

// tick moves the server's clock on, so the next event is listed first.
func (n *networkAuditIntegration) tick() {
	n.now = n.now.Add(time.Second)
	n.server.clock = clock.NewFixed(n.now)
}

// serve runs call as the seeded API key.
func (n *networkAuditIntegration) serve(call networkAuditCall) *httptest.ResponseRecorder {
	n.t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(n.t.Context(), call.method, call.path, strings.NewReader(call.body))
	request.Header.Set("X-Network-ID", networkAuditIntegrationNetworkID)
	request.Header.Set(networkCredentialHeaderName, networkAuditIntegrationPassword)
	call.handler(n.server, recorder, request)
	return recorder
}

// events returns the network's audit events, newest first. It works after
// the network is deleted.
func (n *networkAuditIntegration) events() []db.AuditEvent {
	n.t.Helper()
	events, err := n.queries.ListAuditEvents(n.t.Context(), db.ListAuditEventsParams{PageLimit: 100})
	require.NoError(n.t, err)
	return events
}

// network returns the stored network, or false once it is deleted.
func (n *networkAuditIntegration) network() (db.McNetwork, bool) {
	n.t.Helper()
	network, err := n.queries.GetNetwork(n.t.Context())
	if errors.Is(err, pgx.ErrNoRows) {
		return db.McNetwork{}, false
	}
	require.NoError(n.t, err)
	return network, true
}

// occupyAuditEventID stores an unrelated event and makes the server reuse
// its ID, so the next audit insert fails on the primary key.
func (n *networkAuditIntegration) occupyAuditEventID() {
	n.t.Helper()
	event, err := audit.NewEvent(auditTestActor, audit.Draft{
		Action:   audit.Action("networks.occupy"),
		Resource: audit.Resource{ID: "occupied"},
	})
	require.NoError(n.t, err)
	require.NoError(n.t, n.queries.InsertAuditEvent(n.t.Context(),
		event.InsertParams(mustScanUUID(n.t, auditTestEventID), n.now, "occupy", nil)))
	n.server.idGenerator = fixedAuditIDGenerator{IDGenerator: defaultIDGenerator(), id: auditTestEventID}
}

// requireAPIKeyActor checks that event was recorded by the seeded API key
// with its name.
func requireAPIKeyActor(t *testing.T, event db.AuditEvent) {
	t.Helper()
	require.Equal(t, "api_key", event.ActorType)
	require.Equal(t, networkAuditIntegrationKeyID, event.ActorID)
	require.Equal(t, pgtype.Text{String: networkAuditIntegrationKeyName, Valid: true}, event.ActorName)
}

func TestNetworkWritesRecordAuditEventsThatSurviveTheNetwork(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		n := newNetworkAuditIntegration(t, database)

		response := n.serve(renameNetworkCall)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		network, exists := n.network()
		require.True(t, exists)
		require.Equal(t, "hub-network", network.Name)
		renamed := n.events()[0]
		require.Equal(t, "networks.update", renamed.Action)
		require.Equal(t, networkAuditIntegrationNetworkID, renamed.ResourceID)
		require.Equal(t, pgtype.Text{String: "hub-network", Valid: true}, renamed.ResourceName)
		require.JSONEq(t, `{"name": {"from": "lobby-network", "to": "hub-network"}}`, string(renamed.Changes))
		requireAPIKeyActor(t, renamed)

		n.tick()
		created := n.createAPIKey(`{"name": "deployments"}`)

		n.tick()
		response = n.serve(deleteNetworkCall)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		_, exists = n.network()
		require.False(t, exists, "the network is deleted")

		events := n.events()
		require.Len(t, events, 3, "every event outlives the network")
		deleted := events[0]
		require.Equal(t, "networks.delete", deleted.Action)
		require.Equal(t, mustScanUUID(t, networkAuditIntegrationNetworkID), deleted.NetworkID)
		require.Equal(t, pgtype.Text{String: "hub-network", Valid: true}, deleted.ResourceName)
		require.JSONEq(t, `{"name": {"from": "hub-network", "to": null}}`, string(deleted.Changes))
		requireAPIKeyActor(t, deleted)
		require.Equal(t, "networks.create_api_key", events[1].Action)
		require.Equal(t, renamed, events[2])
		requireNoSecretsInEvents(t, events, networkAuditIntegrationPassword, created.Password)
		return nil
	}))
}

func TestNetworkWritesRollBackWhenAuditFails(t *testing.T) {
	for _, call := range []networkAuditCall{renameNetworkCall, deleteNetworkCall} {
		t.Run(call.method, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				n := newNetworkAuditIntegration(t, database)
				n.occupyAuditEventID()

				response := n.serve(call)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				network, exists := n.network()
				require.True(t, exists, "the delete must roll back with the failed audit insert")
				require.Equal(t, "lobby-network", network.Name, "the rename must roll back with the failed audit insert")
				require.Len(t, n.events(), 1, "only the occupying event exists")
				return nil
			}))
		})
	}
}

// createAPIKey creates an API key with body and returns the response.
func (n *networkAuditIntegration) createAPIKey(body string) models.CreateNetworkPasswordResponse {
	n.t.Helper()
	call := createAPIKeyCall
	call.body = body
	response := n.serve(call)
	require.Equal(n.t, http.StatusCreated, response.Code, response.Body.String())
	var created models.CreateNetworkPasswordResponse
	require.NoError(n.t, json.Unmarshal(response.Body.Bytes(), &created))
	return created
}

// apiKeyCount returns how many API keys the network has.
func (n *networkAuditIntegration) apiKeyCount() int {
	n.t.Helper()
	var count int
	require.NoError(n.t, n.database.QueryRow(n.t.Context(),
		`SELECT count(*) FROM mc_network_passwords WHERE mc_network_id = $1`, networkAuditIntegrationNetworkID).Scan(&count))
	return count
}

// storedHashes returns the network's stored password hashes.
func (n *networkAuditIntegration) storedHashes() []string {
	n.t.Helper()
	return storedPasswordHashes(n.t, n.database, networkAuditIntegrationNetworkID)
}

// storedPasswordHashes returns each stored password SHA-256 of the network in
// hex and in base64, the form encoding/json gives a []byte.
func storedPasswordHashes(t *testing.T, database testsupport.DBTX, networkID string) []string {
	t.Helper()
	rows, err := database.Query(t.Context(), `
		SELECT encode(password_sha256, 'hex') FROM mc_network_passwords WHERE mc_network_id = $1
		UNION ALL
		SELECT encode(password_sha256, 'base64') FROM mc_network_passwords WHERE mc_network_id = $1`, networkID)
	require.NoError(t, err)
	hashes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return hashes
}

func deleteAPIKeyCallFor(id string) networkAuditCall {
	call := deleteAPIKeyCall
	call.path = "/v0/networks/passwords?password_id=" + id
	return call
}

func TestAPIKeyWritesRecordAuditEvents(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		n := newNetworkAuditIntegration(t, database)

		created := n.createAPIKey(`{"name": "deployments"}`)
		hashes := n.storedHashes()
		createdEvent := n.events()[0]
		require.Equal(t, "networks.create_api_key", createdEvent.Action)
		require.Equal(t, "networks", createdEvent.ResourceType)
		require.Equal(t, networkAuditIntegrationNetworkID, createdEvent.ResourceID)
		require.Equal(t, pgtype.Text{String: "lobby-network", Valid: true}, createdEvent.ResourceName)
		require.JSONEq(t, `{"api_key_id": {"from": null, "to": "`+created.PasswordID+`"},
			"api_key_name": {"from": null, "to": "deployments"}}`, string(createdEvent.Changes))
		requireAPIKeyActor(t, createdEvent)

		n.tick()
		response := n.serve(deleteAPIKeyCallFor(created.PasswordID))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		deletedEvent := n.events()[0]
		require.Equal(t, "networks.delete_api_key", deletedEvent.Action)
		require.JSONEq(t, `{"api_key_id": {"from": "`+created.PasswordID+`", "to": null},
			"api_key_name": {"from": "deployments", "to": null}}`, string(deletedEvent.Changes))
		requireAPIKeyActor(t, deletedEvent)

		// Deleting the key the request authenticated with still names it.
		n.tick()
		response = n.serve(deleteAPIKeyCallFor(networkAuditIntegrationKeyID))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Zero(t, n.apiKeyCount())
		ownKeyEvent := n.events()[0]
		require.Equal(t, "networks.delete_api_key", ownKeyEvent.Action)
		requireAPIKeyActor(t, ownKeyEvent)

		events := n.events()
		require.Len(t, events, 3)
		requireNoSecretsInEvents(t, events, append(hashes, created.Password, networkAuditIntegrationPassword)...)
		return nil
	}))
}

func TestAPIKeyWritesRollBackWhenAuditFails(t *testing.T) {
	for _, call := range []networkAuditCall{createAPIKeyCall, deleteAPIKeyCallFor(networkAuditIntegrationKeyID)} {
		t.Run(call.method, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				n := newNetworkAuditIntegration(t, database)
				n.occupyAuditEventID()

				response := n.serve(call)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				require.Equal(t, 1, n.apiKeyCount(), "the write must roll back with the failed audit insert")
				require.Len(t, n.events(), 1, "only the occupying event exists")
				requireNoneOf(t, response.Body.String(), n.storedHashes()...)
				return nil
			}))
		})
	}
}

// register registers a network named name as the seeded API key.
func (n *networkAuditIntegration) register(name string) *httptest.ResponseRecorder {
	n.t.Helper()
	n.server.networkRegistration = transactionalNetworkRegistrationUnitOfWork{beginner: n.server.txBeginner}
	return n.serve(networkAuditCall{
		handler: (*HTTPServer).RegisterNetwork,
		method:  http.MethodPost, path: "/v0/networks/register", body: `{"name": "` + name + `"}`,
	})
}

func TestRegisterNetworkRecordsAuditEventsInTheNewNetwork(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		n := newNetworkAuditIntegration(t, database)

		response := n.register("hub-network")

		require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
		var registered models.RegisterNetworkResponse
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &registered))
		scope, err := n.server.scopeFactory.ForNetwork(registered.NetworkID)
		require.NoError(t, err)
		events, err := scope.Queries().ListAuditEvents(t.Context(), db.ListAuditEventsParams{PageLimit: 100})
		require.NoError(t, err)
		require.Len(t, events, 2)
		network, err := scope.Queries().GetNetwork(t.Context())
		require.NoError(t, err)
		require.Equal(t, "hub-network", network.Name)
		for _, event := range events {
			require.Equal(t, registered.NetworkID, event.ResourceID)
			require.Equal(t, pgtype.Text{String: "hub-network", Valid: true}, event.ResourceName)
			requireAPIKeyActor(t, event)
		}
		actions := []string{events[0].Action, events[1].Action}
		require.ElementsMatch(t, []string{"networks.create", "networks.create_api_key"}, actions)
		require.Empty(t, n.events(), "nothing is recorded in the API key's own network")
		hashes := storedPasswordHashes(t, database, registered.NetworkID)
		require.Len(t, hashes, 2, "the registered network's one password, in hex and base64")
		requireNoSecretsInEvents(t, events, append(hashes, registered.Password, networkAuditIntegrationPassword)...)
		return nil
	}))
}

func TestRegisterNetworkRollsBackWhenTheAuditInsertFails(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		n := newNetworkAuditIntegration(t, database)
		n.occupyAuditEventID()

		response := n.register("rolled-back-network")

		require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
		var count int
		require.NoError(t, database.QueryRow(t.Context(),
			`SELECT count(*) FROM mc_networks WHERE name = 'rolled-back-network'`).Scan(&count))
		require.Zero(t, count, "the registration must roll back with the failed audit insert")
		return nil
	}))
}
