package reconciler

import (
	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// Test fixtures and helpers

// generateTestUUID creates a random UUID for testing
func generateTestUUID() pgtype.UUID {
	b := make([]byte, 16)
	_, err := rand.Read(b)
	if err != nil {
		panic(fmt.Sprintf("failed to generate random UUID: %v", err))
	}

	// Set version (4) and variant bits
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	uuid := pgtype.UUID{}
	_ = uuid.Scan(fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]))
	return uuid
}

func newTestTimestamp(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{
		Time:  t,
		Valid: true,
	}
}

func newTestText(s string) pgtype.Text {
	return pgtype.Text{
		String: s,
		Valid:  true,
	}
}

func newTestInt8(i int64) pgtype.Int8 {
	return pgtype.Int8{
		Int64: i,
		Valid: true,
	}
}

func newTestMcNetwork(name string) db.McNetwork {
	return db.McNetwork{
		ID:        generateTestUUID(),
		Name:      name,
		CreatedAt: newTestTimestamp(time.Now()),
		UpdatedAt: newTestTimestamp(time.Now()),
	}
}

func newTestServerHost(network db.McNetwork, maxMemory int32) db.Serverhost {
	id := generateTestUUID()
	return db.Serverhost{
		ID:            id,
		McNetworkID:   network.ID,
		HostName:      fmt.Sprintf("test-host-%s", id.Bytes[:4]), // Use first 4 bytes for uniqueness
		MaximumMemory: maxMemory,
		LastKeepAlive: newTestTimestamp(time.Now()),
		CreatedAt:     newTestTimestamp(time.Now()),
		UpdatedAt:     newTestTimestamp(time.Now()),
	}
}

func newTestServerGroup(network db.McNetwork, name string, scalingConfig models.ScalingConfig) db.ServerGroup {
	return newTestServerGroupWithActive(network, name, scalingConfig, true)
}

func newTestInactiveServerGroup(network db.McNetwork, name string, scalingConfig models.ScalingConfig) db.ServerGroup {
	return newTestServerGroupWithActive(network, name, scalingConfig, false)
}

func newTestServerGroupWithActive(network db.McNetwork, name string, scalingConfig models.ScalingConfig, active bool) db.ServerGroup {
	configBytes, _ := json.Marshal(scalingConfig)
	return db.ServerGroup{
		ID:            generateTestUUID(),
		McNetworkID:   network.ID,
		Name:          name,
		Type:          "GAME",
		MinMemory:     512,
		MaxMemory:     1024,
		MaxPlayers:    20,
		ScalingConfig: configBytes,
		Active:        active,
		CreatedAt:     newTestTimestamp(time.Now()),
		UpdatedAt:     newTestTimestamp(time.Now()),
	}
}

var testServerNumberSequence int32

func nextTestServerNumber() int32 {
	return atomic.AddInt32(&testServerNumberSequence, 1)
}

func newTestServer(network db.McNetwork, serverGroup db.ServerGroup, serverHost db.Serverhost, maxPlayers int64, state string) db.Server {
	return db.Server{
		ID:            generateTestUUID(),
		McNetworkID:   network.ID,
		ServerGroupID: serverGroup.ID,
		ServerhostID:  serverHost.ID,
		NumericalID:   nextTestServerNumber(),
		Ip:            newTestText("127.0.0.1"),
		Port:          newTestInt8(25565),
		MinMemory:     512,
		MaxMemory:     1024,
		MaxPlayers:    maxPlayers,
		State:         state,
		CreatedAt:     newTestTimestamp(time.Now()),
		UpdatedAt:     newTestTimestamp(time.Now()),
	}
}

func newTestServerWithMetrics(network db.McNetwork, serverGroup db.ServerGroup, serverHost db.Serverhost, playerCount, maxPlayers int64, state string, lastActivity time.Time) util.ServerWithMetrics {
	server := newTestServer(network, serverGroup, serverHost, maxPlayers, state)

	metrics := cache.ServerMetrics{
		CPUUsage:     10.5,
		MemoryUsage:  50.0,
		LastActivity: lastActivity,
		PlayerCount:  playerCount,
		UpdatedAt:    time.Now(),
	}

	return util.ServerWithMetrics{
		Server:       &server,
		Metrics:      metrics,
		MetricsFresh: true,
	}
}

func newTestServerForPersistentServer(persistentServer db.PersistentServer, playerCount int64, state string) util.ServerWithMetrics {
	server := db.Server{
		ID:                 generateTestUUID(),
		McNetworkID:        persistentServer.McNetworkID,
		ServerhostID:       persistentServer.ServerhostID,
		PersistentServerID: persistentServer.ID,
		NumericalID:        nextTestServerNumber(),
		Ip:                 newTestText("127.0.0.1"),
		Port:               newTestInt8(25565),
		MinMemory:          int64(persistentServer.MinMemory),
		MaxMemory:          int64(persistentServer.MaxMemory),
		MaxPlayers:         int64(persistentServer.MaxPlayers),
		State:              state,
		CreatedAt:          newTestTimestamp(time.Now()),
		UpdatedAt:          newTestTimestamp(time.Now()),
	}

	metrics := cache.ServerMetrics{
		CPUUsage:     10.5,
		MemoryUsage:  50.0,
		LastActivity: time.Now(),
		PlayerCount:  playerCount,
		UpdatedAt:    time.Now(),
	}

	return util.ServerWithMetrics{
		Server:       &server,
		Metrics:      metrics,
		MetricsFresh: true,
	}
}

func newTestPersistentServer(network db.McNetwork, serverHost db.Serverhost, name string, active bool) db.PersistentServer {
	id := generateTestUUID()
	properties, _ := json.Marshal(map[string]interface{}{
		"motd": "Test Server",
	})
	workflowsConfig, _ := json.Marshal(map[string]interface{}{
		"startup": []string{"echo 'Starting server'"},
	})

	return db.PersistentServer{
		ID:              id,
		McNetworkID:     network.ID,
		Name:            name,
		Type:            "GAME",
		MinMemory:       512,
		MaxMemory:       2048,
		MaxPlayers:      20,
		Tags:            []string{"test", "persistent"},
		Properties:      properties,
		ServerhostID:    serverHost.ID,
		WorkflowsConfig: workflowsConfig,
		SourceType:      "BLUEPRINT",
		BlueprintID:     generateTestUUID(),
		Image:           newTestText("minecraft:latest"),
		Active:          active,
		CreatedAt:       newTestTimestamp(time.Now()),
		UpdatedAt:       newTestTimestamp(time.Now()),
	}
}

// Helper function to create NetworkInfo with ServerWithMetrics
func newTestNetworkInfo(
	network db.McNetwork,
	servers []util.ServerWithMetrics,
	serverGroups []db.ServerGroup,
	serverHosts []db.Serverhost,
	persistentServers []db.PersistentServer,
	manualStarts []db.ManualServerStart,
) *util.NetworkInfo {
	return util.NewNetworkInfo(network, servers, serverGroups, serverHosts, []db.Blueprint{}, persistentServers, manualStarts, []db.Plugin{}, []db.PluginAssignment{}, nil)
}

// Helper function to create a NetworkReconciler for testing
type testFixture struct {
	network           db.McNetwork
	serverHosts       []db.Serverhost
	serverGroups      []db.ServerGroup
	servers           []util.ServerWithMetrics
	persistentServers []db.PersistentServer
	manualStarts      []db.ManualServerStart
}

func newTestFixture(networkName string) *testFixture {
	network := newTestMcNetwork(networkName)
	return &testFixture{
		network:           network,
		serverHosts:       []db.Serverhost{newTestServerHost(network, 4096)},
		serverGroups:      []db.ServerGroup{},
		servers:           []util.ServerWithMetrics{},
		persistentServers: []db.PersistentServer{},
		manualStarts:      []db.ManualServerStart{},
	}
}

func (fixture *testFixture) defaultHost() db.Serverhost {
	return fixture.serverHosts[0]
}

func (fixture *testFixture) newServerHost(maxMemory int32) db.Serverhost {
	return newTestServerHost(fixture.network, maxMemory)
}

func (fixture *testFixture) serverGroup(name string, scalingConfig models.ScalingConfig) db.ServerGroup {
	return newTestServerGroup(fixture.network, name, scalingConfig)
}

func (fixture *testFixture) slotsGroup(name string, minServers, maxServers, availableSlots int, idleTime string) db.ServerGroup {
	config := newScalingConfig().mode("SLOTS").minServers(minServers).maxServers(maxServers).availableSlots(availableSlots).scaleDown(idleTime, true).build()
	return fixture.serverGroup(name, config)
}

func (fixture *testFixture) serversGroup(name string, minServers, maxServers int, playerThreshold float64, idleTime string) db.ServerGroup {
	config := newScalingConfig().mode("SERVERS").minServers(minServers).maxServers(maxServers).playerThreshold(playerThreshold).scaleDown(idleTime, true).build()
	return fixture.serverGroup(name, config)
}

func (fixture *testFixture) inactiveServerGroup(name string, scalingConfig models.ScalingConfig) db.ServerGroup {
	return newTestInactiveServerGroup(fixture.network, name, scalingConfig)
}

func (fixture *testFixture) persistentServer(host db.Serverhost, name string, active bool) db.PersistentServer {
	return newTestPersistentServer(fixture.network, host, name, active)
}

func (fixture *testFixture) withServerHosts(hosts ...db.Serverhost) *testFixture {
	fixture.serverHosts = hosts
	return fixture
}

func (fixture *testFixture) withServerGroups(groups ...db.ServerGroup) *testFixture {
	fixture.serverGroups = groups
	return fixture
}

func (fixture *testFixture) withServers(servers ...util.ServerWithMetrics) *testFixture {
	fixture.servers = servers
	return fixture
}

func (fixture *testFixture) withPersistentServers(servers ...db.PersistentServer) *testFixture {
	fixture.persistentServers = servers
	return fixture
}

func (fixture *testFixture) networkInfo() *util.NetworkInfo {
	return newTestNetworkInfo(fixture.network, fixture.servers, fixture.serverGroups, fixture.serverHosts, fixture.persistentServers, fixture.manualStarts)
}

func (fixture *testFixture) reconciler() NetworkReconciler {
	return newTestNetworkReconciler(fixture.networkInfo())
}

func (fixture *testFixture) reconcilerWithRollingRestart(state *db.RollingRestart) NetworkReconciler {
	return NewNetworkReconciler(newTestNetworkReconcileInput(fixture.networkInfo(), state))
}

type serverFixtureBuilder struct {
	network       db.McNetwork
	serverGroup   db.ServerGroup
	serverHost    db.Serverhost
	playerCount   int64
	maxPlayers    int64
	serverState   string
	lastActivity  time.Time
	createdAtTime *time.Time
	updatedAtTime *time.Time
}

func (fixture *testFixture) server(serverGroup db.ServerGroup, serverHost db.Serverhost) serverFixtureBuilder {
	return serverFixtureBuilder{
		network:      fixture.network,
		serverGroup:  serverGroup,
		serverHost:   serverHost,
		playerCount:  0,
		maxPlayers:   20,
		serverState:  util.ServerStateAvailable,
		lastActivity: time.Now(),
	}
}

func (builder serverFixtureBuilder) players(count int64) serverFixtureBuilder {
	builder.playerCount = count
	return builder
}

func (builder serverFixtureBuilder) withMaxPlayers(maxPlayers int64) serverFixtureBuilder {
	builder.maxPlayers = maxPlayers
	return builder
}

func (builder serverFixtureBuilder) withState(state string) serverFixtureBuilder {
	builder.serverState = state
	return builder
}

func (builder serverFixtureBuilder) withLastActivity(lastActivity time.Time) serverFixtureBuilder {
	builder.lastActivity = lastActivity
	return builder
}

func (builder serverFixtureBuilder) createdAt(createdAt time.Time) serverFixtureBuilder {
	builder.createdAtTime = &createdAt
	return builder
}

func (builder serverFixtureBuilder) updatedAt(updatedAt time.Time) serverFixtureBuilder {
	builder.updatedAtTime = &updatedAt
	return builder
}

func (builder serverFixtureBuilder) build() util.ServerWithMetrics {
	server := newTestServerWithMetrics(
		builder.network,
		builder.serverGroup,
		builder.serverHost,
		builder.playerCount,
		builder.maxPlayers,
		builder.serverState,
		builder.lastActivity,
	)

	if builder.createdAtTime != nil {
		server.CreatedAt = newTestTimestamp(*builder.createdAtTime)
	}

	if builder.updatedAtTime != nil {
		server.UpdatedAt = newTestTimestamp(*builder.updatedAtTime)
	}

	return server
}

type scalingConfigBuilder struct {
	config models.ScalingConfig
}

func newScalingConfig() scalingConfigBuilder {
	return scalingConfigBuilder{
		config: models.ScalingConfig{
			MinServers: 1,
			MaxServers: 3,
			ScaleDown:  models.ScaleDownConfig{IdleTime: "5m"},
		},
	}
}

func (builder scalingConfigBuilder) mode(mode models.ScalingMode) scalingConfigBuilder {
	builder.config.ScalingMode = mode
	return builder
}

func (builder scalingConfigBuilder) availableSlots(slots int) scalingConfigBuilder {
	builder.config.AvailableSlots = slots
	return builder
}

func (builder scalingConfigBuilder) playerThreshold(threshold float64) scalingConfigBuilder {
	builder.config.PlayerThreshold = threshold
	return builder
}

func (builder scalingConfigBuilder) minServers(minimum int) scalingConfigBuilder {
	builder.config.MinServers = minimum
	return builder
}

func (builder scalingConfigBuilder) maxServers(maximum int) scalingConfigBuilder {
	builder.config.MaxServers = maximum
	return builder
}

func (builder scalingConfigBuilder) scaleDown(idleTime string, ignorePlayers bool) scalingConfigBuilder {
	builder.config.ScaleDown = models.ScaleDownConfig{
		IdleTime:      idleTime,
		IgnorePlayers: ignorePlayers,
	}
	return builder
}

func (builder scalingConfigBuilder) build() models.ScalingConfig {
	return builder.config
}

func newTestNetworkReconciler(networkInfo *util.NetworkInfo) NetworkReconciler {
	return NewNetworkReconciler(newTestNetworkReconcileInput(networkInfo, nil))
}

func newTestNetworkReconcileInput(networkInfo *util.NetworkInfo, restartState *db.RollingRestart) NetworkReconcileInput {
	groups := networkInfo.GetGroups()
	preparedGroups := make([]PreparedGroupReconcileInput, 0, len(groups))
	for _, group := range groups {
		var scalingConfig models.ScalingConfig
		if err := json.Unmarshal(group.ScalingConfig, &scalingConfig); err != nil {
			panic(err)
		}

		reconcileScalingConfig, err := NewReconcileScalingConfig(scalingConfig)
		if err != nil {
			panic(err)
		}

		groupInput := PreparedGroupReconcileInput{
			Group:         group,
			ScalingConfig: reconcileScalingConfig,
		}
		if restartState != nil && restartState.ServerGroupID == group.ID {
			groupInput.RollingRestart = restartState
		}

		preparedGroups = append(preparedGroups, groupInput)
	}
	return NetworkReconcileInput{
		NetworkInfo: networkInfo,
		Groups:      preparedGroups,
	}
}
