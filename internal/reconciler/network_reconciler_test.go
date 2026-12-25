package reconciler

import (
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Test: Full server should trigger scaling up
func TestNetworkReconciler_Reconcile_FullServerShouldScaleUp(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(1, 3, 10, "5m")
	servers := []util.ServerWithMetrics{
		fixture.server(serverGroup, serverHost).
			players(20).
			build(),
	}
	fixture.withServers(servers...)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.NotEmpty(t, plan.ServersToStart, "Should start new servers when current has no available slots")
}

// Test: Server with enough available slots should not trigger scaling
func TestNetworkReconciler_Reconcile_EnoughSlotsShouldNotScale(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(1, 3, 10, "5m")
	servers := []util.ServerWithMetrics{
		fixture.server(serverGroup, serverHost).
			players(5).
			build(),
	}
	fixture.withServers(servers...)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start new servers when we have enough available slots")
}

// Test: Below minimum servers should scale up regardless of available slots
func TestNetworkReconciler_Reconcile_BelowMinServersShouldScale(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(2, 3, 10, "5m")
	servers := []util.ServerWithMetrics{
		fixture.server(serverGroup, serverHost).
			build(),
	}
	fixture.withServers(servers...)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.NotEmpty(t, plan.ServersToStart, "Should start servers to meet minimum server requirement")
}

// Test: At maximum servers should not scale up
func TestNetworkReconciler_Reconcile_AtMaxServersShouldNotScale(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.slotsGroup("lobby", 1, 2, 10, "5m")
	serverHost := fixture.defaultHost()
	servers := []util.ServerWithMetrics{
		fixture.server(serverGroup, serverHost).
			players(20).
			build(),
		fixture.server(serverGroup, serverHost).
			players(20).
			build(),
	}
	fixture.withServerGroups(serverGroup).withServers(servers...)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when at maximum server limit")
}

// Test: Starting servers should be counted in available slots calculation
func TestNetworkReconciler_Reconcile_StartingServersCountedInSlots(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(1, 3, 15, "5m")
	servers := []util.ServerWithMetrics{
		fixture.server(serverGroup, serverHost).
			players(20).
			build(),
		fixture.server(serverGroup, serverHost).
			withState(util.ServerStateStarting).
			build(),
	}
	fixture.withServers(servers...)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start servers when starting servers provide enough future slots")
}

// Test: No server groups should return empty result
func TestNetworkReconciler_Reconcile_NoServerGroups(t *testing.T) {
	fixture := newTestFixture("test-network")
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart)
	assert.Empty(t, plan.ServersToStop)
}

// Test: Server group with no existing servers should start minimum servers
func TestNetworkReconciler_Reconcile_NoServersShouldStartMinimum(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverGroup := fixture.slotsGroup("lobby", 2, 4, 20, "5m")
	fixture.withServerGroups(serverGroup)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.NotEmpty(t, plan.ServersToStart, "Should start servers when no servers exist and MinServers > 0")
}

// Test: MinServers 0 should allow scale down
func TestNetworkReconciler_Reconcile_MinServersZeroShouldStop(t *testing.T) {
	fixture, serverGroup, serverHost := newSlotsFixture(0, 3, 0, "5m")

	servers := []util.ServerWithMetrics{
		fixture.server(serverGroup, serverHost).
			build(),
	}
	fixture.withServers(servers...)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.NotEmpty(t, plan.ServersToStop, "Should stop server when MinServers is 0")

	if len(plan.ServersToStop) > 0 {
		stoppedServerID := plan.ServersToStop[0]
		assert.Equal(t, servers[0].ID.String(), stoppedServerID, "Should stop the correct server")
	}
}

func TestNetworkReconcilerBoundsStartsForAbsurdStoredCounts(t *testing.T) {
	t.Parallel()

	const absurd = 1_000_000_000_000_000
	tests := []struct {
		name  string
		group func(fixture *testFixture) db.ServerGroup
	}{
		{name: "servers mode", group: func(fixture *testFixture) db.ServerGroup {
			return fixture.serversGroup("lobby", absurd, absurd, 0.8, "5m")
		}},
		{name: "slots mode", group: func(fixture *testFixture) db.ServerGroup {
			return fixture.slotsGroup("lobby", absurd, absurd, absurd, "5m")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fixture := newTestFixture("test-network")
			fixture.withServerGroups(tt.group(fixture))
			reconciler := fixture.reconciler()

			plan := reconciler.Reconcile()

			assert.Len(t, plan.ServersToStart, models.MaxServerGroupServers)
		})
	}
}
