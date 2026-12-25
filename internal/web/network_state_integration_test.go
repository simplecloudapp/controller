//go:build integration

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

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

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const (
	fixtureNetworkID = "0d000000-0000-4000-8000-000000000001"
	fixturePassword  = "network-state-fixture-password"
)

var fixtureNow = time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)

// routesByBodyName are the reads a client copy answers, and the snapshot.
var routesByBodyName = map[string]string{
	"network-state.pb":        "/v0/network-state",
	"servers.json":            "/v0/servers",
	"server-groups.json":      "/v0/server-groups",
	"persistent-servers.json": "/v0/persistent-servers",
}

type fixtureCase struct {
	name    string
	seed    string
	metrics map[string]cache.ServerMetrics
}

func TestNetworkStateItemsBuildTheHTTPListObjects(t *testing.T) {
	for _, fixture := range listNetworkStateFixtureCases() {
		t.Run(fixture.name, func(t *testing.T) {
			bodies := getFixtureBodies(t, fixture)

			requireItemsBuildTheHTTPListObjects(t, unmarshalNetworkState(t, bodies), bodies)
		})
	}
}

func TestValuesDerivedFromTheNetworkStateEqualTheHTTPLists(t *testing.T) {
	for _, fixture := range listNetworkStateFixtureCases() {
		t.Run(fixture.name, func(t *testing.T) {
			bodies := getFixtureBodies(t, fixture)

			requireDerivedValuesMatchHTTP(t, unmarshalNetworkState(t, bodies), bodies)
		})
	}
}

func TestWriteResponseCarriesARevisionAtOrAboveItsOwn(t *testing.T) {
	pool := newFixtureDatabase(t, severalGroupsSeed)
	handler := newFixtureHandler(t, pool, nil)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPut,
		"/v0/servers/properties?server_id=0d000000-0000-4000-8000-000000000201",
		bytes.NewBufferString(`{"properties":{"written":true}}`))
	addFixtureCredentials(request)
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	head, err := db.New(pool).GetNetworkStateHead(t.Context(), parseFixtureUUID(fixtureNetworkID))
	require.NoError(t, err)
	headers := sentHeaders(t, recorder)
	require.Equal(t, uint64(head.Revision), parseHeaderUint(t, headers.Get(networkstate.RevisionHeader)),
		"the revision of the write itself, the last one of the network")
	require.Equal(t, uint64(head.HistoryID), parseHeaderUint(t, headers.Get(networkstate.HistoryIDHeader)))
}

func TestWriteAnnouncesTheChangeToTheRelays(t *testing.T) {
	pool := newFixtureDatabase(t, severalGroupsSeed)
	handler := newFixtureHandler(t, pool, nil)
	relayConnection, err := natsgo.Connect(webIntegrationEnvironment.NATSURL())
	require.NoError(t, err)
	t.Cleanup(relayConnection.Close)
	changed := make(chan pgtype.UUID, 16)
	require.NoError(t, networkstate.SubscribeToChangeAnnouncements(relayConnection, changed))
	require.NoError(t, relayConnection.Flush())
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPut,
		"/v0/servers/properties?server_id=0d000000-0000-4000-8000-000000000201",
		bytes.NewBufferString(`{"properties":{"written":true}}`))
	addFixtureCredentials(request)

	handler.ServeHTTP(httptest.NewRecorder(), request)

	for {
		select {
		case networkID := <-changed:
			if networkID == parseFixtureUUID(fixtureNetworkID) {
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the write was not announced")
		}
	}
}

func TestStateEventOfAWriteCarriesARevisionAtOrAboveItsOwn(t *testing.T) {
	tests := []struct {
		name    string
		seed    string
		method  string
		path    string
		body    string
		status  int
		changes []announcedChange
	}{
		{
			name:   "server properties",
			seed:   severalGroupsSeed,
			method: http.MethodPut,
			path:   "/v0/servers/properties?server_id=0d000000-0000-4000-8000-000000000201",
			body:   `{"properties":{"written":true}}`,
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "server.updated", entityKind: "server", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000201")},
			},
		},
		{
			name:   "server properties patch",
			seed:   severalGroupsSeed,
			method: http.MethodPatch,
			path:   "/v0/servers/properties?server_id=0d000000-0000-4000-8000-000000000201",
			body:   `{"properties":{"written":true}}`,
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "server.updated", entityKind: "server", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000201")},
			},
		},
		{
			name:   "server properties delete",
			seed:   propertiesSeed,
			method: http.MethodDelete,
			path:   "/v0/servers/properties?server_id=0d000000-0000-4000-8000-000000000203",
			body:   `{"keys":["flag"]}`,
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "server.updated", entityKind: "server", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000203")},
			},
		},
		{
			name:   "server patch",
			seed:   severalGroupsSeed,
			method: http.MethodPatch,
			path:   "/v0/servers?server_id=0d000000-0000-4000-8000-000000000201",
			body:   `{"max_players":30,"state":"INGAME"}`,
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "server.updated", entityKind: "server", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000201")},
				{eventName: "server.state-changed", entityKind: "server", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000201")},
			},
		},
		{
			name:   "server group create",
			seed:   severalGroupsSeed,
			method: http.MethodPost,
			path:   "/v0/server-groups",
			body:   serverGroupAuditIntegrationBody,
			status: http.StatusCreated,
			changes: []announcedChange{
				{eventName: "group.created", entityKind: "server_group", readEntityID: readCreatedID("server_group_id")},
			},
		},
		{
			name:   "server group update",
			seed:   severalGroupsSeed,
			method: http.MethodPut,
			path:   "/v0/server-groups?server_group_id=0d000000-0000-4000-8000-000000000301",
			body:   serverGroupAuditIntegrationBody,
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "group.updated", entityKind: "server_group", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000301")},
			},
		},
		{
			name:   "server group patch",
			seed:   severalGroupsSeed,
			method: http.MethodPatch,
			path:   "/v0/server-groups?server_group_id=0d000000-0000-4000-8000-000000000301",
			// The seeded group has empty configs, which a patch must replace.
			body:   `{"max_players":30,"deployment":{"strategy":"REPLACE","hosts":[]},"scaling":` + conversionScalingJSON + `}`,
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "group.updated", entityKind: "server_group", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000301")},
			},
		},
		{
			name:   "server group properties",
			seed:   severalGroupsSeed,
			method: http.MethodPut,
			path:   "/v0/server-groups/properties?server_group_id=0d000000-0000-4000-8000-000000000301",
			body:   `{"properties":{"written":true}}`,
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "group.updated", entityKind: "server_group", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000301")},
			},
		},
		{
			name:   "server group properties patch",
			seed:   severalGroupsSeed,
			method: http.MethodPatch,
			path:   "/v0/server-groups/properties?server_group_id=0d000000-0000-4000-8000-000000000301",
			body:   `{"properties":{"written":true}}`,
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "group.updated", entityKind: "server_group", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000301")},
			},
		},
		{
			name:   "server group properties delete",
			seed:   propertiesSeed,
			method: http.MethodDelete,
			path:   "/v0/server-groups/properties?server_group_id=0d000000-0000-4000-8000-000000000301",
			body:   `{"keys":["large"]}`,
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "group.updated", entityKind: "server_group", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000301")},
			},
		},
		{
			name:   "server group delete",
			seed:   severalGroupsSeed,
			method: http.MethodDelete,
			path:   "/v0/server-groups?server_group_id=0d000000-0000-4000-8000-000000000303",
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "group.deleted", entityKind: "server_group", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000303")},
			},
		},
		{
			name:   "persistent server create",
			seed:   persistentServersSeed,
			method: http.MethodPost,
			path:   "/v0/persistent-servers",
			body:   persistentAuditIntegrationBody,
			status: http.StatusCreated,
			changes: []announcedChange{
				{eventName: "persistent-server.created", entityKind: "persistent_server", readEntityID: readCreatedID("persistent_server_id")},
			},
		},
		{
			name:   "persistent server update",
			seed:   persistentServersSeed,
			method: http.MethodPut,
			path:   "/v0/persistent-servers?persistent_server_id=0d000000-0000-4000-8000-000000000402",
			body:   persistentAuditIntegrationBody,
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "persistent-server.updated", entityKind: "persistent_server", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000402")},
			},
		},
		{
			name:   "persistent server patch",
			seed:   persistentServersSeed,
			method: http.MethodPatch,
			path:   "/v0/persistent-servers?persistent_server_id=0d000000-0000-4000-8000-000000000402",
			body:   `{"max_players":60}`,
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "persistent-server.updated", entityKind: "persistent_server", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000402")},
			},
		},
		{
			name:   "persistent server delete",
			seed:   persistentServersSeed,
			method: http.MethodDelete,
			path:   "/v0/persistent-servers?persistent_server_id=0d000000-0000-4000-8000-000000000402",
			status: http.StatusOK,
			changes: []announcedChange{
				{eventName: "persistent-server.deleted", entityKind: "persistent_server", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000402")},
			},
		},
		{
			name: "server group to persistent server conversion",
			// Only an inactive group without servers converts.
			seed:   severalGroupsSeed + `UPDATE server_groups SET active = false WHERE id = '0d000000-0000-4000-8000-000000000303';`,
			method: http.MethodPost,
			path:   "/v0/server-groups/convert-to-persistent?server_group_id=0d000000-0000-4000-8000-000000000303",
			body:   `{"serverhost_id":"` + fixtureServerhostID + `"}`,
			status: http.StatusCreated,
			changes: []announcedChange{
				{eventName: "group.deleted", entityKind: "server_group", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000303")},
				{eventName: "persistent-server.created", entityKind: "persistent_server", readEntityID: readCreatedID("persistent_server_id")},
			},
		},
		{
			name:   "persistent server to group conversion",
			seed:   persistentServersSeed,
			method: http.MethodPost,
			path:   "/v0/persistent-servers/convert-to-group?persistent_server_id=0d000000-0000-4000-8000-000000000402",
			body:   `{"deployment":{"hosts":[]},"scaling":` + conversionScalingJSON + `}`,
			status: http.StatusCreated,
			changes: []announcedChange{
				{eventName: "persistent-server.deleted", entityKind: "persistent_server", readEntityID: returnSeededID("0d000000-0000-4000-8000-000000000402")},
				{eventName: "group.created", entityKind: "server_group", readEntityID: readCreatedID("server_group_id")},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pool := newFixtureDatabase(t, test.seed)
			handler := newFixtureHandler(t, pool, nil)
			eventSubscriptions := make([]*natsgo.Subscription, len(test.changes))
			for index, change := range test.changes {
				eventSubscriptions[index] = subscribeFixtureEvents(t, change.eventName)
			}
			request := httptest.NewRequestWithContext(t.Context(), test.method, test.path, bytes.NewBufferString(test.body))
			addFixtureCredentials(request)
			recorder := httptest.NewRecorder()

			handler.ServeHTTP(recorder, request)

			require.Equal(t, test.status, recorder.Code, recorder.Body.String())
			head, err := db.New(pool).GetNetworkStateHead(t.Context(), parseFixtureUUID(fixtureNetworkID))
			require.NoError(t, err)
			historyID := uint64(head.HistoryID)
			headers := sentHeaders(t, recorder)
			require.Equal(t, historyID, parseHeaderUint(t, headers.Get(networkstate.HistoryIDHeader)), "response")
			responseRevision := parseHeaderUint(t, headers.Get(networkstate.RevisionHeader))
			for index, change := range test.changes {
				entityID := change.readEntityID(t, recorder.Body.Bytes())
				changeRevision, err := testsupport.ReadLastChangeRevision(t.Context(), pool, change.entityKind, entityID)
				require.NoError(t, err)
				require.GreaterOrEqual(t, responseRevision, changeRevision, "response, "+change.eventName)
				event, err := eventSubscriptions[index].NextMsg(5 * time.Second)
				require.NoError(t, err, change.eventName)
				eventRevision := parseHeaderUint(t, event.Header.Get(networkstate.RevisionHeader))
				require.GreaterOrEqual(t, eventRevision, changeRevision, change.eventName)
				require.Equal(t, historyID, parseHeaderUint(t, event.Header.Get(networkstate.HistoryIDHeader)), change.eventName)
			}
		})
	}
}

// announcedChange is a change a write makes and the state event that
// announces it.
type announcedChange struct {
	eventName    string
	entityKind   string
	readEntityID entityIDReader
}

// entityIDReader returns the id of the changed entity: a seeded entity's id,
// or a created entity's id from the write's response.
type entityIDReader func(t *testing.T, responseBody []byte) string

func returnSeededID(id string) entityIDReader {
	return func(*testing.T, []byte) string { return id }
}

func readCreatedID(responseIDMember string) entityIDReader {
	return func(t *testing.T, responseBody []byte) string {
		return requireStringMember(t, responseBody, responseIDMember)
	}
}

func subscribeFixtureEvents(t *testing.T, eventName string) *natsgo.Subscription {
	t.Helper()
	subscription, err := webIntegrationEnvironment.NATS().SubscribeSync(fixtureNetworkID + ".event." + eventName)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, subscription.Unsubscribe()) })
	require.NoError(t, webIntegrationEnvironment.NATS().Flush())
	return subscription
}

func newFixtureDatabase(t *testing.T, seed string) *pgxpool.Pool {
	t.Helper()
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	pool := database.Pool()

	_, err = pool.Exec(t.Context(), `INSERT INTO mc_networks (id, name) VALUES ($1, 'fixture')`, fixtureNetworkID)
	require.NoError(t, err)
	_, err = db.New(pool).AddNetworkPassword(t.Context(), db.AddNetworkPasswordParams{
		McNetworkID:    parseFixtureUUID(fixtureNetworkID),
		PasswordSha256: networkpassword.Hash(fixturePassword),
	})
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), fixtureServerhostSeed+seed)
	require.NoError(t, err)
	return pool
}

func newFixtureHandler(t *testing.T, pool *pgxpool.Pool, metrics map[string]cache.ServerMetrics) http.Handler {
	t.Helper()
	metricsStore := fixtureMetricsStore(metrics)
	metadataCache := cache.NewMemoryStore(time.Minute, 20)
	t.Cleanup(func() { require.NoError(t, metadataCache.Close()) })
	publisherConnection, err := natsgo.Connect(webIntegrationEnvironment.NATSURL())
	require.NoError(t, err)
	natsManager := natspkg.NewConnectionManager(publisherConnection)
	t.Cleanup(natsManager.Close)
	server := &HTTPServer{
		publisher:            events.NewEventPublisher(natsManager, metricsStore, networkstate.NewPrimaryCommitReporter(pool, natsManager)),
		dbPool:               pool,
		txBeginner:           pool,
		scopeFactory:         networkscope.NewFactory(pool, nil),
		networkAuthenticator: auth.NewNetworkCredentialAuthenticator(db.New(pool), nil, nil),
		metricsStore:         metricsStore,
		metadataStore:        cache.NewMetadataStore(metadataCache, time.Minute),
		clock:                clock.NewFixed(fixtureNow),
		networkStateLoader: networkstate.NewNetworkStateLoader(pool, metricsStore,
			func() time.Time { return fixtureNow }),
		commitReporter: networkstate.NewPrimaryCommitReporter(pool, natsManager),
	}
	mux := http.NewServeMux()
	registerScopedRoutes(mux, networkScopedRoutes, server.networkScoped)
	return mux
}

func getFixtureBodies(t *testing.T, fixture fixtureCase) map[string][]byte {
	t.Helper()
	pool := newFixtureDatabase(t, fixture.seed)
	setFixtureCopyMode(t, pool, "answer")
	handler := newFixtureHandler(t, pool, fixture.metrics)
	bodies := map[string][]byte{}
	for bodyName, path := range routesByBodyName {
		bodies[bodyName] = getFixtureBody(t, handler, path)
	}
	return bodies
}

func unmarshalNetworkState(t *testing.T, bodies map[string][]byte) *pb.NetworkState {
	t.Helper()
	var state pb.NetworkState
	require.NoError(t, proto.Unmarshal(bodies["network-state.pb"], &state))
	return &state
}

func getFixtureBody(t *testing.T, handler http.Handler, path string) []byte {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	addFixtureCredentials(request)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code, "%s: %s", path, recorder.Body.String())
	return recorder.Body.Bytes()
}

func addFixtureCredentials(request *http.Request) {
	request.Header.Set("X-Network-ID", fixtureNetworkID)
	request.Header.Set(networkCredentialHeaderName, fixturePassword)
}

// requireItemsBuildTheHTTPListObjects checks that a client builds the HTTP
// lists' objects from the items alone, given the values it computes itself:
// a group's stats and a persistent server's player_count.
func requireItemsBuildTheHTTPListObjects(t *testing.T, state *pb.NetworkState, bodies map[string][]byte) {
	t.Helper()
	servers := indexItemsByID(state.GetServers())
	groups := indexItemsByID(state.GetServerGroups())
	persistentServers := indexItemsByID(state.GetPersistentServers())

	for _, object := range requireListMember(t, bodies["servers.json"], "servers") {
		server := servers[requireStringMember(t, object, "server_id")]
		require.NotNil(t, server)
		httpProperties := requireJSONMember(t, object, "properties")
		require.Equal(t, string(server.GetPropertiesJson()), string(httpProperties))
	}
	for _, object := range requireListMember(t, bodies["server-groups.json"], "server_groups") {
		group := groups[requireStringMember(t, object, "server_group_id")]
		require.NotNil(t, group)
		var httpStats models.ServerGroupStats
		require.NoError(t, json.Unmarshal(requireJSONMember(t, object, "stats"), &httpStats))
		built, err := json.Marshal(buildServerGroupSummary(t, group, httpStats))
		require.NoError(t, err)
		require.Equal(t, string(object), string(built))
	}
	for _, object := range requireListMember(t, bodies["persistent-servers.json"], "persistent_servers") {
		persistentServer := persistentServers[requireStringMember(t, object, "persistent_server_id")]
		require.NotNil(t, persistentServer)
		var httpPlayerCount int
		require.NoError(t, json.Unmarshal(requireJSONMember(t, object, "player_count"), &httpPlayerCount))
		built, err := json.Marshal(buildPersistentServerSummary(t, persistentServer, httpPlayerCount))
		require.NoError(t, err)
		require.Equal(t, string(object), string(built))
	}
}

func buildServerGroupSummary(t *testing.T, group *pb.StateServerGroup, stats models.ServerGroupStats) models.ServerGroupSummary {
	t.Helper()
	summary := models.ServerGroupSummary{
		ServerGroupID: formatItemID(group.GetId()),
		Name:          group.GetName(),
		Type:          group.GetType(),
		MinMemory:     int(group.GetMinMemory()),
		MaxMemory:     int(group.GetMaxMemory()),
		MaxPlayers:    int(group.GetMaxPlayers()),
		Priority:      int(group.GetPriority()),
		Tags:          buildTags(group.GetTags()),
		Source:        buildSourceConfig(group.GetSourceType(), group.GetBlueprintId(), group.Image),
		Active:        group.GetActive(),
		Stats:         stats,
		CreatedAt:     formatTimestamp(time.UnixMicro(group.GetCreatedAtMicros())),
		UpdatedAt:     formatTimestamp(time.UnixMicro(group.GetUpdatedAtMicros())),
	}
	require.NoError(t, json.Unmarshal(group.GetPropertiesJson(), &summary.Properties))
	require.NoError(t, json.Unmarshal(group.GetDeploymentJson(), &summary.Deployment))
	require.NoError(t, json.Unmarshal(group.GetScalingJson(), &summary.Scaling))
	require.NoError(t, json.Unmarshal(group.GetWorkflowsJson(), &summary.Workflows))
	return summary
}

func buildPersistentServerSummary(t *testing.T, persistentServer *pb.StatePersistentServer, playerCount int) models.PersistentServerSummary {
	t.Helper()
	summary := models.PersistentServerSummary{
		PersistentServerID: formatItemID(persistentServer.GetId()),
		Name:               persistentServer.GetName(),
		Type:               persistentServer.GetType(),
		MinMemory:          int(persistentServer.GetMinMemory()),
		MaxMemory:          int(persistentServer.GetMaxMemory()),
		MaxPlayers:         int(persistentServer.GetMaxPlayers()),
		Priority:           int(persistentServer.GetPriority()),
		Tags:               buildTags(persistentServer.GetTags()),
		Source:             buildSourceConfig(persistentServer.GetSourceType(), persistentServer.GetBlueprintId(), persistentServer.Image),
		PlayerCount:        playerCount,
		Active:             persistentServer.GetActive(),
		CreatedAt:          formatTimestamp(time.UnixMicro(persistentServer.GetCreatedAtMicros())),
		UpdatedAt:          formatTimestamp(time.UnixMicro(persistentServer.GetUpdatedAtMicros())),
	}
	if persistentServer.ServerhostId != nil {
		serverhostID := formatItemID(persistentServer.GetServerhostId())
		summary.ServerhostID = &serverhostID
	}
	require.NoError(t, json.Unmarshal(persistentServer.GetPropertiesJson(), &summary.Properties))
	require.NoError(t, json.Unmarshal(persistentServer.GetWorkflowsJson(), &summary.Workflows))
	return summary
}

// buildTags gives an empty list for absent tags: the column is NOT NULL, and
// a proto list does not tell empty from absent.
func buildTags(tags []string) []string {
	if tags == nil {
		return []string{}
	}
	return tags
}

func buildSourceConfig(sourceType string, blueprintID []byte, image *string) models.SourceConfig {
	source := models.SourceConfig{Type: sourceType, Image: image}
	if blueprintID != nil {
		id := formatItemID(blueprintID)
		source.Blueprint = &id
	}
	return source
}

func formatItemID(id []byte) string {
	return pgtype.UUID{Bytes: [16]byte(id), Valid: true}.String()
}

// groupStats is the stats member of a server group in the group list.
type groupStats struct {
	TotalServers   int            `json:"total_servers"`
	ServersByState map[string]int `json:"servers_by_state"`
	OnlinePlayers  int            `json:"online_players"`
}

// requireDerivedValuesMatchHTTP computes a group's stats and a persistent
// server's player_count from the snapshot alone, as a client must, and
// compares them with the HTTP lists.
func requireDerivedValuesMatchHTTP(t *testing.T, state *pb.NetworkState, bodies map[string][]byte) {
	t.Helper()
	playerCountsByServerID := map[string]int{}
	for _, metrics := range state.GetMetrics() {
		playerCountsByServerID[string(metrics.GetServerId())] = int(metrics.GetPlayerCount())
	}
	for _, object := range requireListMember(t, bodies["server-groups.json"], "server_groups") {
		groupID := parseFixtureUUID(requireStringMember(t, object, "server_group_id"))
		var httpStats groupStats
		require.NoError(t, json.Unmarshal(requireJSONMember(t, object, "stats"), &httpStats))
		derivedStats := deriveGroupStats(state, groupID, playerCountsByServerID)
		require.Equal(t, httpStats, derivedStats)
	}
	for _, object := range requireListMember(t, bodies["persistent-servers.json"], "persistent_servers") {
		persistentServerID := parseFixtureUUID(requireStringMember(t, object, "persistent_server_id"))
		var httpPlayerCount int
		require.NoError(t, json.Unmarshal(requireJSONMember(t, object, "player_count"), &httpPlayerCount))
		derivedPlayerCount := derivePersistentServerPlayerCount(state, persistentServerID, playerCountsByServerID)
		require.Equal(t, httpPlayerCount, derivedPlayerCount)
	}
}

func deriveGroupStats(state *pb.NetworkState, groupID pgtype.UUID, playerCountsByServerID map[string]int) groupStats {
	stats := groupStats{ServersByState: map[string]int{}}
	for _, server := range state.GetServers() {
		if !bytes.Equal(server.GetServerGroupId(), groupID.Bytes[:]) {
			continue
		}
		stats.TotalServers++
		stats.ServersByState[server.GetState()]++
		if isRunningState(server.GetState()) {
			stats.OnlinePlayers += playerCountsByServerID[string(server.GetId())]
		}
	}
	return stats
}

func derivePersistentServerPlayerCount(state *pb.NetworkState, persistentServerID pgtype.UUID, playerCountsByServerID map[string]int) int {
	playerCount := 0
	for _, server := range state.GetServers() {
		if !bytes.Equal(server.GetPersistentServerId(), persistentServerID.Bytes[:]) {
			continue
		}
		if isRunningState(server.GetState()) {
			playerCount += playerCountsByServerID[string(server.GetId())]
		}
	}
	return playerCount
}

func isRunningState(state string) bool {
	return state == "AVAILABLE" || state == "INGAME"
}

func requireJSONMember(t *testing.T, object []byte, name string) json.RawMessage {
	t.Helper()
	var members map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(object, &members))
	value, ok := members[name]
	require.True(t, ok, "member %s missing", name)
	return value
}

func requireStringMember(t *testing.T, object []byte, name string) string {
	t.Helper()
	var value string
	require.NoError(t, json.Unmarshal(requireJSONMember(t, object, name), &value))
	return value
}

func requireListMember(t *testing.T, body []byte, name string) []json.RawMessage {
	t.Helper()
	var list []json.RawMessage
	require.NoError(t, json.Unmarshal(requireJSONMember(t, body, name), &list))
	return list
}

type stateItem interface{ GetId() []byte }

func indexItemsByID[T stateItem](items []T) map[string]T {
	byID := make(map[string]T, len(items))
	for _, item := range items {
		byID[formatItemID(item.GetId())] = item
	}
	return byID
}

func parseFixtureUUID(value string) pgtype.UUID {
	var id pgtype.UUID
	if err := id.Scan(value); err != nil {
		panic(err)
	}
	return id
}

func parseHeaderUint(t *testing.T, value string) uint64 {
	t.Helper()
	parsed, err := strconv.ParseUint(value, 10, 64)
	require.NoError(t, err, "header value %q", value)
	return parsed
}

// fixtureMetricsStore holds metrics with the given UpdatedAt, which the real
// store would overwrite with the time of the write.
type fixtureMetricsStore map[string]cache.ServerMetrics

func (s fixtureMetricsStore) GetServerMetrics(_ context.Context, serverID string) (cache.ServerMetrics, error) {
	metrics, ok := s[serverID]
	if !ok {
		return cache.ServerMetrics{}, cache.ErrKeyNotFound
	}
	return metrics, nil
}

func (s fixtureMetricsStore) GetBulkServerMetrics(_ context.Context, serverIDs []string) (map[string]cache.ServerMetrics, error) {
	found := map[string]cache.ServerMetrics{}
	for _, serverID := range serverIDs {
		if metrics, ok := s[serverID]; ok {
			found[serverID] = metrics
		}
	}
	return found, nil
}

var errFixtureMetricsReadOnly = errors.New("fixture metrics are read-only")

func (s fixtureMetricsStore) SetServerMetrics(context.Context, string, cache.ServerMetrics) error {
	return errFixtureMetricsReadOnly
}
func (s fixtureMetricsStore) SetPlayerCount(context.Context, string, int64) error {
	return errFixtureMetricsReadOnly
}
func (s fixtureMetricsStore) GetPlayerCount(context.Context, string) (int64, error) {
	return 0, cache.ErrKeyNotFound
}
func (s fixtureMetricsStore) SetServerActivity(context.Context, string, time.Time) error {
	return errFixtureMetricsReadOnly
}
func (s fixtureMetricsStore) GetServerActivity(context.Context, string) (time.Time, error) {
	return time.Time{}, cache.ErrKeyNotFound
}
func (s fixtureMetricsStore) SetServerHeapUsage(context.Context, string, float64) error {
	return errFixtureMetricsReadOnly
}
func (s fixtureMetricsStore) GetServerHeapUsage(context.Context, string) (*float64, error) {
	return nil, nil
}
func (s fixtureMetricsStore) DeleteServerData(context.Context, string) error {
	return errFixtureMetricsReadOnly
}
func (s fixtureMetricsStore) Close() error { return nil }

func TestReadResponseCarriesNoRevision(t *testing.T) {
	pool := newFixtureDatabase(t, severalGroupsSeed)
	handler := newFixtureHandler(t, pool, nil)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/servers", nil)
	addFixtureCredentials(request)
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	headers := sentHeaders(t, recorder)
	require.Empty(t, headers.Get(networkstate.RevisionHeader), "a read paid for a revision read it does not need")
	require.Empty(t, headers.Get(networkstate.HistoryIDHeader))
}

func TestNetworkStateInOffModeReturnsNoSnapshot(t *testing.T) {
	pool := newFixtureDatabase(t, severalGroupsSeed)
	handler := newFixtureHandler(t, pool, nil)

	response := getNetworkState(t, handler)

	require.Equal(t, http.StatusNoContent, response.Code)
	require.Empty(t, response.Body.Bytes())
}

func TestNetworkStateReturnsModeAndSnapshotTogether(t *testing.T) {
	for mode, want := range map[string]pb.StateCopyMode{
		"sync":   pb.StateCopyMode_STATE_COPY_MODE_SYNC,
		"answer": pb.StateCopyMode_STATE_COPY_MODE_ANSWER,
	} {
		t.Run(mode, func(t *testing.T) {
			pool := newFixtureDatabase(t, severalGroupsSeed)
			setFixtureCopyMode(t, pool, mode)
			handler := newFixtureHandler(t, pool, nil)

			response := getNetworkState(t, handler)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Equal(t, protobufContentType, response.Header().Get("Content-Type"))
			var state pb.NetworkState
			require.NoError(t, proto.Unmarshal(response.Body.Bytes(), &state))
			require.Equal(t, want, state.GetCopyMode())
			require.NotEmpty(t, state.GetServers())
		})
	}
}

func getNetworkState(t *testing.T, handler http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v0/network-state", nil)
	addFixtureCredentials(request)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func setFixtureCopyMode(t *testing.T, pool *pgxpool.Pool, copyMode string) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `UPDATE mc_networks SET state_copy_mode = $1 WHERE id = $2`, copyMode, fixtureNetworkID)
	require.NoError(t, err)
}
