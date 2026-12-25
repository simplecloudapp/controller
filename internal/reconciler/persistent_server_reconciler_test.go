package reconciler

import (
	"controller-v2/internal/network/util"
	"testing"

	"github.com/stretchr/testify/assert"
)

// PERSISTENT SERVER TESTS

// Test: Active persistent server without existing server should start
func TestNetworkReconciler_Reconcile_ActivePersistentServerShouldStart(t *testing.T) {
	fixture := newTestFixture("test-network")
	persistentServer := fixture.persistentServer(fixture.defaultHost(), "persistent-lobby", true)
	fixture.withPersistentServers(persistentServer)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1, "Should start persistent server when it's active and no server exists")
	assert.True(t, plan.ServersToStart[0].IsPersistent, "Started server should be marked as persistent")
	assert.Equal(t, persistentServer.ID, plan.ServersToStart[0].PersistentServer.ID, "Should start the correct persistent server")
}

// Test: Multiple persistent servers with mixed active states
func TestNetworkReconciler_Reconcile_MultiplePersistentServersMixedStates(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverHost := fixture.defaultHost()
	persistentServerLobby := fixture.persistentServer(serverHost, "persistent-lobby", true)
	persistentServerGame := fixture.persistentServer(serverHost, "persistent-game", false)
	persistentServerHub := fixture.persistentServer(serverHost, "persistent-hub", true)
	fixture.withPersistentServers(persistentServerLobby, persistentServerGame, persistentServerHub)

	server1 := newTestServerForPersistentServer(persistentServerLobby, 5, util.ServerStateAvailable)
	server2 := newTestServerForPersistentServer(persistentServerGame, 3, util.ServerStateAvailable)
	fixture.withServers(server1, server2)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()

	activeStarts := 0
	for _, candidate := range plan.ServersToStart {
		if candidate.IsPersistent && candidate.PersistentServer.ID == persistentServerHub.ID {
			activeStarts++
		}
	}
	assert.Equal(t, 1, activeStarts, "Should start server for active persistent server without existing server")
	assert.Contains(t, plan.ServersToStop, server2.ID.String(), "Should stop server for inactive persistent server")
	assert.NotContains(t, plan.ServersToStop, server1.ID.String(), "Should not stop server for active persistent server")
}

// Test: Persistent server should respect host preferences
func TestNetworkReconciler_Reconcile_PersistentServerShouldRespectHostPreferences(t *testing.T) {
	fixture := newTestFixture("test-network")
	primaryHost := fixture.defaultHost()
	secondaryHost := fixture.newServerHost(8192)
	fixture.withServerHosts(primaryHost, secondaryHost)

	persistentServer := fixture.persistentServer(secondaryHost, "persistent-specific-host", true)
	fixture.withPersistentServers(persistentServer)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1, "Should start persistent server")

	candidate := plan.ServersToStart[0]
	assert.True(t, candidate.IsPersistent, "Started server should be persistent")
	assert.NotEmpty(t, candidate.HostPreferences, "Should have host preferences")

	foundPreferredHost := false
	for _, hostPref := range candidate.HostPreferences {
		if hostPref.HostID == secondaryHost.ID.String() {
			foundPreferredHost = true
			break
		}
	}
	assert.True(t, foundPreferredHost, "Should prefer the host specified in persistent server configuration")
}

// ADDITIONAL PERSISTENT SERVER ACTIVE/INACTIVE TESTS

// Test: Inactive persistent server should stop server even with players
func TestNetworkReconciler_Reconcile_InactivePersistentServerShouldStopServerWithPlayers(t *testing.T) {
	fixture := newTestFixture("test-network")
	persistentServer := fixture.persistentServer(fixture.defaultHost(), "persistent-lobby", false)
	fixture.withPersistentServers(persistentServer)

	existingServer := newTestServerForPersistentServer(persistentServer, 15, util.ServerStateAvailable)
	fixture.withServers(existingServer)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStop, 1, "Should stop server when persistent server is inactive, even with players")
	assert.Contains(t, plan.ServersToStop, existingServer.ID.String())
}

// Test: Inactive persistent server should stop server in starting state
func TestNetworkReconciler_Reconcile_InactivePersistentServerShouldStopStartingServer(t *testing.T) {
	fixture := newTestFixture("test-network")
	persistentServer := fixture.persistentServer(fixture.defaultHost(), "persistent-lobby", false)
	fixture.withPersistentServers(persistentServer)

	existingServer := newTestServerForPersistentServer(persistentServer, 0, util.ServerStateStarting)
	fixture.withServers(existingServer)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStop, 1, "Should stop server when persistent server is inactive, even if starting")
	assert.Contains(t, plan.ServersToStop, existingServer.ID.String())
}

// Test: Active persistent server should not stop existing server
func TestNetworkReconciler_Reconcile_ActivePersistentServerShouldNotStop(t *testing.T) {
	fixture := newTestFixture("test-network")
	persistentServer := fixture.persistentServer(fixture.defaultHost(), "persistent-lobby", true)
	fixture.withPersistentServers(persistentServer)

	existingServer := newTestServerForPersistentServer(persistentServer, 5, util.ServerStateAvailable)
	fixture.withServers(existingServer)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start another server when active persistent server is already running")
	assert.Empty(t, plan.ServersToStop, "Should not stop active persistent server")
}

// Test: Inactive persistent server without a running server should not act
func TestNetworkReconciler_Reconcile_InactivePersistentServerWithoutRunningServerShouldNoop(t *testing.T) {
	fixture := newTestFixture("test-network")
	persistentServer := fixture.persistentServer(fixture.defaultHost(), "persistent-lobby", false)
	fixture.withPersistentServers(persistentServer)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStart, "Should not start inactive persistent server")
	assert.Empty(t, plan.ServersToStop, "Should not stop any servers when none exist")
}

// Test: Multiple persistent servers - all inactive should stop all, start none
func TestNetworkReconciler_Reconcile_AllInactivePersistentServers(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverHost := fixture.defaultHost()
	persistentServerLobby := fixture.persistentServer(serverHost, "persistent-lobby", false)
	persistentServerGame := fixture.persistentServer(serverHost, "persistent-game", false)
	persistentServerHub := fixture.persistentServer(serverHost, "persistent-hub", false)
	fixture.withPersistentServers(persistentServerLobby, persistentServerGame, persistentServerHub)

	server1 := newTestServerForPersistentServer(persistentServerLobby, 5, util.ServerStateAvailable)
	server2 := newTestServerForPersistentServer(persistentServerGame, 3, util.ServerStateAvailable)
	fixture.withServers(server1, server2)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStop, 2, "Should stop all servers for inactive persistent servers")
	assert.Contains(t, plan.ServersToStop, server1.ID.String())
	assert.Contains(t, plan.ServersToStop, server2.ID.String())
	assert.Empty(t, plan.ServersToStart, "Should not start any servers when all persistent servers are inactive")
}

// Test: Multiple persistent servers - all active should start all missing
func TestNetworkReconciler_Reconcile_AllActivePersistentServersShouldStartMissing(t *testing.T) {
	fixture := newTestFixture("test-network")
	serverHost := fixture.defaultHost()
	persistentServerLobby := fixture.persistentServer(serverHost, "persistent-lobby", true)
	persistentServerGame := fixture.persistentServer(serverHost, "persistent-game", true)
	persistentServerHub := fixture.persistentServer(serverHost, "persistent-hub", true)
	fixture.withPersistentServers(persistentServerLobby, persistentServerGame, persistentServerHub)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 3, "Should start all missing servers for active persistent servers")

	for _, candidate := range plan.ServersToStart {
		assert.True(t, candidate.IsPersistent, "All started servers should be marked as persistent")
	}

	assert.Empty(t, plan.ServersToStop, "Should not stop any servers")
}
