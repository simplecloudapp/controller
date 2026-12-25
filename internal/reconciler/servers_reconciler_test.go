package reconciler

import (
	"testing"
	"time"

	"controller-v2/internal/network/util"

	"github.com/stretchr/testify/assert"
)

func TestServersReconcilerCalculateServersToStartClampsToRemainingCapacity(t *testing.T) {
	t.Parallel()

	reconciler := ServersReconciler{
		scalingConfig: ReconcileScalingConfig{MinServers: 5, MaxServers: 3},
	}
	counts := ServerCounts{Ingame: 2, Total: 2}

	gotCount, gotReason := reconciler.calculateServersToStart(counts)

	assert.Equal(t, 1, gotCount, "five servers are needed for the minimum, but only one fits below the maximum")
	assert.Equal(t, ReasonBelowMinServers, gotReason)
}

// SERVERS MODE SCALING TESTS

// Test: SERVERS mode - Below threshold servers should trigger scaling up to meet MinServers
func TestNetworkReconciler_Reconcile_ServersMode_BelowThresholdShouldScaleUp(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 2, 5, 0.8, "5m")
	serverHost := fixture.defaultHost()
	server := fixture.server(serverGroup, serverHost).
		players(15).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(server)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.NotEmpty(t, plan.ServersToStart, "Should start servers when below-threshold server count is less than MinServers")
}

// Test: SERVERS mode - Enough servers below threshold should not scale up
func TestNetworkReconciler_Reconcile_ServersMode_EnoughBelowThresholdShouldNotScale(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 2, 5, 0.8, "5m")
	serverHost := fixture.defaultHost()
	serverOne := fixture.server(serverGroup, serverHost).
		players(15).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	serverTwo := fixture.server(serverGroup, serverHost).
		players(10).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(serverOne, serverTwo)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when we have enough servers below threshold")
}

// Test: SERVERS mode - Servers above threshold should not count toward MinServers
func TestNetworkReconciler_Reconcile_ServersMode_AboveThresholdShouldNotCount(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 2, 5, 0.8, "5m")
	serverHost := fixture.defaultHost()
	serverOne := fixture.server(serverGroup, serverHost).
		players(17).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	serverTwo := fixture.server(serverGroup, serverHost).
		players(18).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(serverOne, serverTwo)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 2, "Should start servers when all existing servers are above threshold")
}

// Test: SERVERS mode - Starting servers should count toward MinServers
func TestNetworkReconciler_Reconcile_ServersMode_StartingServersShouldCount(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 2, 5, 0.8, "5m")
	serverHost := fixture.defaultHost()
	availableServer := fixture.server(serverGroup, serverHost).
		players(10).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	startingServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateStarting).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(availableServer, startingServer)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when starting servers count toward MinServers")
}

// Test: SERVERS mode - Registered servers should count toward MinServers
func TestNetworkReconciler_Reconcile_ServersMode_RegisteredServersShouldCount(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 3, 5, 0.8, "5m")
	serverHost := fixture.defaultHost()
	availableServer := fixture.server(serverGroup, serverHost).
		players(5).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	startingServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateStarting).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	preparingServer := fixture.server(serverGroup, serverHost).
		players(8).
		withState(util.ServerStatePreparing).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(availableServer, startingServer, preparingServer)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should count registered servers toward MinServers requirement")
}

// Test: SERVERS mode - Ingame servers should not count toward MinServers but should count toward MaxServers
func TestNetworkReconciler_Reconcile_ServersMode_IngameServersShouldNotCountForMin(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverHost := fixture.defaultHost()
	serverGroup := fixture.serversGroup("lobby", 2, 3, 0.8, "5m")
	availableServer := fixture.server(serverGroup, serverHost).
		players(10).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	ingameServerOne := fixture.server(serverGroup, serverHost).
		players(15).
		withState(util.ServerStateIngame).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	ingameServerTwo := fixture.server(serverGroup, serverHost).
		players(18).
		withState(util.ServerStateIngame).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(availableServer, ingameServerOne, ingameServerTwo)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when at MaxServers limit, even if below MinServers for available servers")
}

// Test: SERVERS mode - MaxServers should include all server states
func TestNetworkReconciler_Reconcile_ServersMode_MaxServersIncludesAllStates(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverHost := fixture.defaultHost()
	serverGroup := fixture.serversGroup("lobby", 3, 2, 0.8, "5m")
	availableServer := fixture.server(serverGroup, serverHost).
		players(5).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	startingServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateStarting).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(availableServer, startingServer)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not exceed MaxServers even when MinServers requirement is not met")
}

// Test: SERVERS mode - No servers should start MinServers
func TestNetworkReconciler_Reconcile_ServersMode_NoServersShouldStartMinServers(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 2, 4, 0.8, "5m")
	fixture.withServerGroups(serverGroup)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 2, "Should start servers when no servers exist and MinServers > 0")
}

// Test: SERVERS mode - PlayerThreshold edge cases (exactly at threshold)
func TestNetworkReconciler_Reconcile_ServersMode_PlayerThresholdEdgeCases(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverHost := fixture.defaultHost()
	serverGroup := fixture.serversGroup("lobby", 2, 4, 0.8, "5m")
	atThresholdServer := fixture.server(serverGroup, serverHost).
		players(16).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	belowThresholdServer := fixture.server(serverGroup, serverHost).
		players(15).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(atThresholdServer, belowThresholdServer)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1, "Should start servers when server at exact threshold doesn't count as below")
}

// Test: SERVERS mode - PlayerThreshold 0 should count all available servers
func TestNetworkReconciler_Reconcile_ServersMode_PlayerThresholdZeroCountsAllAvailable(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverHost := fixture.defaultHost()
	serverGroup := fixture.serversGroup("lobby", 2, 4, 0, "5m")
	serverOne := fixture.server(serverGroup, serverHost).
		players(20).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	serverTwo := fixture.server(serverGroup, serverHost).
		players(20).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(serverOne, serverTwo)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when PlayerThreshold is 0 and MinServers is met")
}

// Test: SERVERS mode - PlayerThreshold >= 1 should count all available servers
func TestNetworkReconciler_Reconcile_ServersMode_PlayerThresholdOneCountsAllAvailable(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverHost := fixture.defaultHost()
	serverGroup := fixture.serversGroup("lobby", 2, 4, 1, "5m")
	serverOne := fixture.server(serverGroup, serverHost).
		players(20).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	serverTwo := fixture.server(serverGroup, serverHost).
		players(20).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(serverOne, serverTwo)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when PlayerThreshold is 1 and MinServers is met")
}

// Test: SERVERS mode - MaxPlayers 0 should not count toward MinServers
func TestNetworkReconciler_Reconcile_ServersMode_ZeroMaxPlayersShouldNotCount(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverHost := fixture.defaultHost()
	serverGroup := fixture.serversGroup("lobby", 1, 3, 0.8, "5m")
	zeroCapacityServer := fixture.server(serverGroup, serverHost).
		players(0).
		withMaxPlayers(0).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(zeroCapacityServer)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1, "Should start server when only available server has zero capacity")
}

// Test: SERVERS mode - Inactive server group should stop all servers
func TestNetworkReconciler_Reconcile_ServersMode_InactiveGroup_ShouldStopAllServers(t *testing.T) {
	fixture := newTestFixture("test-network")
	scalingConfig := newScalingConfig().mode("SERVERS").minServers(2).maxServers(5).playerThreshold(0.8).scaleDown("5m", false).build()
	serverGroup := fixture.inactiveServerGroup("lobby", scalingConfig)
	serverHost := fixture.defaultHost()
	serverOne := fixture.server(serverGroup, serverHost).
		players(5).
		withLastActivity(time.Now()).
		build()
	serverTwo := fixture.server(serverGroup, serverHost).
		players(15).
		withLastActivity(time.Now()).
		build()
	startingServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateStarting).
		withLastActivity(time.Now()).
		build()

	fixture.withServerGroups(serverGroup).withServers(serverOne, serverTwo, startingServer)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStop, 3, "Should stop all servers when group is inactive")
	assert.Contains(t, plan.ServersToStop, serverOne.ID.String())
	assert.Contains(t, plan.ServersToStop, serverTwo.ID.String())
	assert.Contains(t, plan.ServersToStop, startingServer.ID.String())
	assert.Empty(t, plan.ServersToStart, "Should not start any servers when group is inactive")
}

// Test: SERVERS mode - Inactive server group should not start new servers
func TestNetworkReconciler_Reconcile_ServersMode_InactiveGroup_ShouldNotStartServers(t *testing.T) {
	fixture := newTestFixture("test-network")
	scalingConfig := newScalingConfig().mode("SERVERS").minServers(3).maxServers(5).playerThreshold(0.8).scaleDown("5m", false).build()
	serverGroup := fixture.inactiveServerGroup("lobby", scalingConfig)

	fixture.withServerGroups(serverGroup)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when group is inactive, even if below MinServers")
}

// Test: SERVERS mode - Should not start servers when already at max
func TestNetworkReconciler_Reconcile_ServersMode_AtMaxServersShouldNotStart(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 2, 2, 0.8, "5m")
	serverHost := fixture.defaultHost()
	serverOne := fixture.server(serverGroup, serverHost).
		players(0).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	serverTwo := fixture.server(serverGroup, serverHost).
		players(0).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(serverOne, serverTwo)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when MaxServers is already reached")
}

// Test: SERVERS mode - All servers switch to recent cleanup state
func TestServersReconciler_Reconcile_AllServersRecentCleanupShouldCount(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 2, 4, 0.8, "5m")
	serverHost := fixture.defaultHost()
	server1 := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withLastActivity(time.Now().Add(-time.Hour)).
		updatedAt(time.Now().Add(-1 * time.Second)).
		build()
	server2 := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withLastActivity(time.Now().Add(-time.Hour)).
		updatedAt(time.Now().Add(-2 * time.Second)).
		build()

	fixture.withServerGroups(serverGroup).withServers(server1, server2)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when all recent cleanup servers meet MinServers")
}

// Test: SERVERS mode - All servers switch to old cleanup state
func TestServersReconciler_Reconcile_AllServersOldCleanupShouldNotCount(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 2, 4, 0.8, "5m")
	serverHost := fixture.defaultHost()
	server1 := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withLastActivity(time.Now().Add(-time.Hour)).
		updatedAt(time.Now().Add(-5 * time.Second)).
		build()
	server2 := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withLastActivity(time.Now().Add(-time.Hour)).
		updatedAt(time.Now().Add(-10 * time.Second)).
		build()

	fixture.withServerGroups(serverGroup).withServers(server1, server2)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 2, "Should start servers when all old cleanup servers don't count")
}

// Test: SERVERS mode - Mix of recent and old cleanup servers
func TestServersReconciler_Reconcile_MixedCleanupServers(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 2, 4, 0.8, "5m")
	serverHost := fixture.defaultHost()
	recentCleanup := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withLastActivity(time.Now().Add(-time.Hour)).
		updatedAt(time.Now().Add(-2 * time.Second)).
		build()
	oldCleanup := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withLastActivity(time.Now().Add(-time.Hour)).
		updatedAt(time.Now().Add(-10 * time.Second)).
		build()

	fixture.withServerGroups(serverGroup).withServers(recentCleanup, oldCleanup)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1, "Should start 1 server when only recent cleanup counts toward MinServers")
}

// Test: SERVERS mode - Cleanup server with available server (MinServers check)
func TestServersReconciler_Reconcile_CleanupAndAvailableServersMeetMinServers(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 2, 4, 0.8, "5m")
	serverHost := fixture.defaultHost()
	availableServer := fixture.server(serverGroup, serverHost).
		players(10).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	cleanupServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withLastActivity(time.Now().Add(-time.Hour)).
		updatedAt(time.Now().Add(-1 * time.Second)).
		build()

	fixture.withServerGroups(serverGroup).withServers(availableServer, cleanupServer)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when available + recent cleanup meet MinServers")
}

// Test: SERVERS mode - Old cleanup server should NOT count toward MaxServers
func TestServersReconciler_Reconcile_OldCleanupServerDoesNotCountTowardMaxServers(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 2, 2, 0.8, "5m")
	serverHost := fixture.defaultHost()
	availableServer := fixture.server(serverGroup, serverHost).
		players(5).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	oldCleanupServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withLastActivity(time.Now().Add(-time.Hour)).
		updatedAt(time.Now().Add(-10 * time.Second)).
		build()

	fixture.withServerGroups(serverGroup).withServers(availableServer, oldCleanupServer)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1, "Should start server when old cleanup doesn't count toward MinServers or MaxServers")
}

// Test: SERVERS mode - Cleanup server at threshold boundary (4 seconds)
func TestServersReconciler_Reconcile_CleanupServerAtExactBoundary(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 1, 3, 0.8, "5m")
	serverHost := fixture.defaultHost()
	server := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withLastActivity(time.Now().Add(-time.Hour)).
		updatedAt(time.Now().Add(-4 * time.Second)).
		build()

	fixture.withServerGroups(serverGroup).withServers(server)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.NotEmpty(t, plan.ServersToStart, "Should start servers when cleanup server is at exact 4 second boundary")
}

// Test: SERVERS mode - Cleanup server with PlayerThreshold check
func TestServersReconciler_Reconcile_CleanupServerAlwaysBelowThreshold(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 2, 4, 0.1, "5m")
	serverHost := fixture.defaultHost()
	availableServer := fixture.server(serverGroup, serverHost).
		players(10).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()
	cleanupServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withLastActivity(time.Now().Add(-time.Hour)).
		updatedAt(time.Now().Add(-1 * time.Second)).
		build()

	fixture.withServerGroups(serverGroup).withServers(availableServer, cleanupServer)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1, "Should start 1 server when only cleanup server is below threshold")
}

func TestServersReconciler_Reconcile_StoppingServerBlocksStart(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.serversGroup("lobby", 1, 2, 0.8, "5m")
	serverHost := fixture.defaultHost()
	stoppingServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateStopping).
		withLastActivity(time.Now().Add(-time.Hour)).
		build()

	fixture.withServerGroups(serverGroup).withServers(stoppingServer)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start a replacement while a STOPPING server row still exists")
}
