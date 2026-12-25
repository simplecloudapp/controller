package reconciler

import (
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/network/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newSlotsFixture(minServers, maxServers, availableSlots int, idleTime string) (*testFixture, db.ServerGroup, db.Serverhost) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.slotsGroup("lobby", minServers, maxServers, availableSlots, idleTime)
	serverHost := fixture.defaultHost()
	fixture.withServerGroups(serverGroup)
	return fixture, serverGroup, serverHost
}

func TestSlotsReconciler_Reconcile_NotEnoughSlots_ShouldNotStop(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(1, 3, 10, "5m")
	servers := []util.ServerWithMetrics{
		fixture.server(serverGroup, serverHost).players(5).build(),
		fixture.server(serverGroup, serverHost).players(15).build(),
	}
	fixture.withServers(servers...)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStop, "Should stop idle server when exceeding IdleTime and above MinServers")
}

func TestSlotsReconcilerWithZeroGroupMaxPlayersStillEnforcesMinServers(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.slotsGroup("lobby", 1, 3, 10, "5m")
	serverGroup.MaxPlayers = 0
	fixture.withServerGroups(serverGroup)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()

	assert.Len(t, plan.ServersToStart, 1, "a group without player capacity can only be sized by min_servers")
}

func TestSlotsReconcilerDoesNotScaleDownWithMissingOrStaleMetrics(t *testing.T) {
	tests := []struct {
		name      string
		updatedAt time.Time
	}{
		{name: "missing metrics"},
		{name: "stale metrics", updatedAt: time.Now().Add(-time.Hour)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixture, serverGroup, serverHost := newSlotsFixture(1, 3, 10, "5m")
			servers := []util.ServerWithMetrics{
				fixture.server(serverGroup, serverHost).players(0).build(),
				fixture.server(serverGroup, serverHost).players(0).build(),
			}
			servers[0].Metrics.UpdatedAt = tt.updatedAt
			servers[0].MetricsFresh = false
			fixture.withServers(servers...)

			plan := fixture.reconciler().Reconcile()

			assert.Empty(t, plan.ServersToStop)
			assert.Nil(t, plan.GroupDecisions[0].ScaleDown)
		})
	}
}

func TestSlotsReconcilerTreatsUnknownAvailableCapacityAsZero(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(1, 3, 10, "5m")
	server := fixture.server(serverGroup, serverHost).
		players(0).
		withMaxPlayers(100).
		build()
	server.MetricsFresh = false
	fixture.withServers(server)

	plan := fixture.reconciler().Reconcile()

	require.Len(t, plan.ServersToStart, 1)
	require.NotNil(t, plan.GroupDecisions[0].ScaleUp)
	assert.Equal(t, ReasonBelowMinAvailableSlots, plan.GroupDecisions[0].ScaleUp.Reason)
	assert.Equal(t, 0, plan.GroupDecisions[0].ScaleUp.AvailableSlots)
}

// Test: SLOTS mode - scale down
func TestSlotsReconciler_Reconcile_EnoughSlots_IdleServerHasPlayers(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(1, 3, 10, "5m")

	servers := []util.ServerWithMetrics{
		fixture.server(serverGroup, serverHost).players(1).build(),
		fixture.server(serverGroup, serverHost).players(2).build(),
	}
	fixture.withServers(servers...)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStop, 1, "Should stop idle server when exceeding slot threshold")
}

// Test: SLOTS mode - Should not stop servers with players when ignore_players is false
func TestSlotsReconciler_Reconcile_EnoughSlots_IgnorePlayersFalse(t *testing.T) {
	fixture := newTestFixture("test-network")
	scalingConfig := newScalingConfig().mode("SLOTS").minServers(1).maxServers(3).availableSlots(10).scaleDown("5m", false).build()
	serverGroup := fixture.serverGroup("lobby", scalingConfig)
	serverHost := fixture.defaultHost()

	servers := []util.ServerWithMetrics{
		fixture.server(serverGroup, serverHost).players(1).build(),
		fixture.server(serverGroup, serverHost).players(2).build(),
	}
	fixture.withServerGroups(serverGroup).withServers(servers...)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStop, "Should not stop servers with players when ignore_players is false")
}

// Test: SLOTS mode - Server in recent cleanup state should count as available (no new server started)
func TestSlotsReconciler_Reconcile_RecentCleanupServerShouldCountAsAvailable(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(1, 3, 10, "5m")
	server := fixture.server(serverGroup, serverHost).
		players(5).
		withState(util.ServerStateCleanup).
		updatedAt(time.Now()).
		build()

	fixture.withServers(server)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when recent cleanup server provides enough slots")
}

// Test: SLOTS mode - No active servers should still respect MinServers
func TestSlotsReconciler_Reconcile_OnlyCleanupServersShouldRespectMinServers(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(2, 4, 20, "5m")
	recentCleanup := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		updatedAt(time.Now().Add(-1 * time.Second)).
		build()

	fixture.withServers(recentCleanup)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1, "Should start servers to meet MinServers even if cleanup counts for slots")
}

// Test: SLOTS mode - Should not stop servers when available slots equal threshold
func TestSlotsReconciler_Reconcile_ShouldNotStopWhenSlotsAtThreshold(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.slotsGroup("lobby", 1, 3, 100, "5m")
	serverHost := fixture.defaultHost()

	serverOne := fixture.server(serverGroup, serverHost).
		withMaxPlayers(100).
		players(0).
		build()
	serverTwo := fixture.server(serverGroup, serverHost).
		withMaxPlayers(100).
		players(50).
		build()

	fixture.withServerGroups(serverGroup).withServers(serverOne, serverTwo)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStop, "Should not stop servers when remaining slots equal required threshold")
}

// Test: SLOTS mode - Should start only up to MaxServers
func TestSlotsReconciler_Reconcile_ShouldRespectMaxServersWhenStarting(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.slotsGroup("lobby", 1, 2, 200, "5m")
	serverHost := fixture.defaultHost()

	serverOne := fixture.server(serverGroup, serverHost).
		withMaxPlayers(50).
		players(0).
		build()

	fixture.withServerGroups(serverGroup).withServers(serverOne)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1, "Should not exceed MaxServers when starting new servers")
}

// Test: SLOTS mode - Server in old cleanup state should not count as available (new server started)
func TestSlotsReconciler_Reconcile_OldCleanupServerShouldNotCountAsAvailable(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(1, 3, 10, "5m")
	server := fixture.server(serverGroup, serverHost).
		players(5).
		withState(util.ServerStateCleanup).
		updatedAt(time.Now().Add(-5 * time.Second)).
		build()

	fixture.withServers(server)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1, "Should start servers when old cleanup server doesn't count as available")
}

// Test: SLOTS mode - All servers switch to recent cleanup state (should still count, no new servers)
func TestSlotsReconciler_Reconcile_AllServersRecentCleanupShouldCount(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(2, 4, 30, "5m")
	server1 := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		updatedAt(time.Now().Add(-1 * time.Second)).
		build()
	server2 := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		updatedAt(time.Now().Add(-2 * time.Second)).
		build()

	fixture.withServers(server1, server2)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when all recent cleanup servers provide enough slots and meet MinServers")
}

// Test: SLOTS mode - Mix of recent and old cleanup servers
func TestSlotsReconciler_Reconcile_MixedCleanupServers(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(2, 4, 30, "5m")
	recentCleanup := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		updatedAt(time.Now().Add(-2 * time.Second)).
		build()
	oldCleanup := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		updatedAt(time.Now().Add(-10 * time.Second)).
		build()

	fixture.withServers(recentCleanup, oldCleanup)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1, "Should start servers when only recent cleanup counts")
}

// Test: SLOTS mode - Mix of recent and old cleanup servers
func TestSlotsReconciler_Reconcile_AllCleanupMinTwo(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(2, 4, 30, "5m")
	recentCleanup := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		updatedAt(time.Now().Add(-10 * time.Second)).
		build()
	oldCleanup := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		updatedAt(time.Now().Add(-10 * time.Second)).
		build()

	fixture.withServers(recentCleanup, oldCleanup)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 2, "Should start servers when only recent cleanup counts")
}

// Test: SLOTS mode - Cleanup server at exactly 4 seconds (boundary test)
func TestSlotsReconciler_Reconcile_CleanupServerAtExactBoundary(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(1, 3, 10, "5m")
	server := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		updatedAt(time.Now().Add(-4 * time.Second)).
		build()

	fixture.withServers(server)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1, "Should start servers when cleanup server is at exact boundary (4 seconds)")
}

// Test: SLOTS mode - Cleanup server just under 4 seconds (should count)
func TestSlotsReconciler_Reconcile_CleanupServerJustUnderBoundary(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(1, 3, 10, "5m")
	server := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		updatedAt(time.Now().Add(-3900 * time.Millisecond)).
		build()

	fixture.withServers(server)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when cleanup server is just under boundary")
}

// INACTIVE SERVER GROUP TESTS - SLOTS MODE

// Test: SLOTS mode - Inactive server group should stop all servers
func TestSlotsReconciler_Reconcile_InactiveGroup_ShouldStopAllServers(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.inactiveServerGroup("lobby", newScalingConfig().mode("SLOTS").minServers(2).maxServers(5).availableSlots(10).scaleDown("5m", true).build())
	serverHost := fixture.defaultHost()

	servers := []util.ServerWithMetrics{
		fixture.server(serverGroup, serverHost).players(5).build(),
		fixture.server(serverGroup, serverHost).players(10).build(),
		fixture.server(serverGroup, serverHost).withState(util.ServerStateStarting).build(),
	}
	fixture.withServerGroups(serverGroup).withServers(servers...)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStop, 3, "Should stop all servers when group is inactive")
	assert.Contains(t, plan.ServersToStop, servers[0].ID.String())
	assert.Contains(t, plan.ServersToStop, servers[1].ID.String())
	assert.Contains(t, plan.ServersToStop, servers[2].ID.String())
	assert.Empty(t, plan.ServersToStart, "Should not start any servers when group is inactive")
}

// Test: SLOTS mode - Inactive server group should not start new servers even when below min
func TestSlotsReconciler_Reconcile_InactiveGroup_ShouldNotStartServers(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.inactiveServerGroup("lobby", newScalingConfig().mode("SLOTS").minServers(3).maxServers(5).availableSlots(20).scaleDown("5m", true).build())
	fixture.withServerGroups(serverGroup)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when group is inactive, even if below MinServers")
	assert.Empty(t, plan.ServersToStop, "Should not stop any servers when none exist")
}

// Test: SLOTS mode - Should not stop a server when remaining capacity depends on CLEANUP server
func TestSlotsReconciler_Reconcile_ShouldNotStopWhenCapacityDependsOnCleanup(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.slotsGroup("lobby", 1, 5, 100, "5m")
	serverHost := fixture.defaultHost()
	cleanupServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withMaxPlayers(100).
		updatedAt(time.Now().Add(-1 * time.Second)).
		build()

	servers := []util.ServerWithMetrics{
		cleanupServer,
		fixture.server(serverGroup, serverHost).withMaxPlayers(100).build(),
		fixture.server(serverGroup, serverHost).withMaxPlayers(100).build(),
	}
	fixture.withServerGroups(serverGroup).withServers(servers...)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStop, "Should not stop server when remaining AVAILABLE capacity (100) would be below threshold (150)")
}

// Test: SLOTS mode - Should allow stopping a server when real AVAILABLE capacity is sufficient
func TestSlotsReconciler_Reconcile_ShouldStopWhenAvailableCapacitySufficient(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.slotsGroup("lobby", 1, 5, 100, "5m")
	serverHost := fixture.defaultHost()
	cleanupServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withMaxPlayers(100).
		updatedAt(time.Now().Add(-1 * time.Second)).
		build()

	servers := []util.ServerWithMetrics{
		cleanupServer,
		fixture.server(serverGroup, serverHost).withMaxPlayers(100).build(),
		fixture.server(serverGroup, serverHost).withMaxPlayers(100).build(),
		fixture.server(serverGroup, serverHost).withMaxPlayers(100).build(),
	}
	fixture.withServerGroups(serverGroup).withServers(servers...)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStop, 1, "Should stop one server when AVAILABLE capacity after stop (200) is >= threshold (150)")
}

// Test: SLOTS mode - Should still count CLEANUP servers when deciding to start
func TestSlotsReconciler_Reconcile_CleanupShouldCountForScaleUp(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(1, 3, 100, "5m")
	cleanupServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withMaxPlayers(100).
		updatedAt(time.Now().Add(-1 * time.Second)).
		build()

	fixture.withServers(cleanupServer)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start new server when recent CLEANUP server preserves slot capacity")
}

func TestSlotsReconciler_Reconcile_StoppingServerBlocksStart(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(1, 2, 10, "5m")
	stoppingServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateStopping).
		withMaxPlayers(10).
		build()

	fixture.withServers(stoppingServer)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start a replacement while a STOPPING server row still exists")
}
