package reconciler

import (
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newSlotsRollingRestartFixture(minServers, maxServers, availableSlots int) (*testFixture, db.ServerGroup, db.Serverhost, db.RollingRestart) {
	fixture := newTestFixture("test-network")
	config := newScalingConfig().mode("SLOTS").minServers(minServers).maxServers(maxServers).availableSlots(availableSlots).scaleDown("5m", true).build()
	serverGroup := fixture.serverGroup("lobby", config)
	serverHost := fixture.defaultHost()
	restartState := db.RollingRestart{
		ServerGroupID: serverGroup.ID,
		StartedAt:     pgtype.Timestamptz{Time: time.Now().Add(-time.Hour), Valid: true},
	}

	fixture.withServerGroups(serverGroup)
	return fixture, serverGroup, serverHost, restartState
}

func TestSlotsReconciler_Reconcile_RollingRestartStopsOldServer(t *testing.T) {
	fixture, serverGroup, serverHost, restartState := newSlotsRollingRestartFixture(1, 3, 10)

	oldServer := fixture.server(serverGroup, serverHost).
		players(0).
		createdAt(restartState.StartedAt.Time.Add(-10 * time.Minute)).
		build()
	newServer := fixture.server(serverGroup, serverHost).
		players(0).
		createdAt(restartState.StartedAt.Time.Add(10 * time.Minute)).
		build()

	fixture.withServers(oldServer, newServer)
	reconciler := fixture.reconcilerWithRollingRestart(&restartState)

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStop, 1)
	assert.Contains(t, plan.ServersToStop, oldServer.ID.String())
	assert.NotContains(t, plan.ServersToStop, newServer.ID.String())
}

func TestSlotsReconciler_Reconcile_RollingRestartStartsNewServersForCapacity(t *testing.T) {
	fixture, serverGroup, serverHost, restartState := newSlotsRollingRestartFixture(2, 4, 30)

	oldServer := fixture.server(serverGroup, serverHost).
		players(0).
		createdAt(restartState.StartedAt.Time.Add(-10 * time.Minute)).
		build()
	newServer := fixture.server(serverGroup, serverHost).
		players(0).
		createdAt(restartState.StartedAt.Time.Add(10 * time.Minute)).
		build()

	fixture.withServers(oldServer, newServer)
	reconciler := fixture.reconcilerWithRollingRestart(&restartState)

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStart, 1)
	assert.Equal(t, serverGroup.ID, plan.ServersToStart[0].Group.ID)
}

func TestSlotsReconciler_RollingRestartTreatsUnknownNewCapacityAsZero(t *testing.T) {
	fixture, serverGroup, serverHost, restartState := newSlotsRollingRestartFixture(1, 3, 10)

	oldServer := fixture.server(serverGroup, serverHost).
		players(0).
		withMaxPlayers(100).
		createdAt(restartState.StartedAt.Time.Add(-10 * time.Minute)).
		build()
	newServer := fixture.server(serverGroup, serverHost).
		players(0).
		withMaxPlayers(100).
		createdAt(restartState.StartedAt.Time.Add(10 * time.Minute)).
		build()
	newServer.MetricsFresh = false

	fixture.withServers(oldServer, newServer)
	plan := fixture.reconcilerWithRollingRestart(&restartState).Reconcile()

	require.Len(t, plan.ServersToStart, 1)
	require.NotNil(t, plan.GroupDecisions[0].ScaleUp)
	assert.Equal(t, ReasonBelowMinAvailableSlots, plan.GroupDecisions[0].ScaleUp.Reason)
	assert.Equal(t, 0, plan.GroupDecisions[0].ScaleUp.AvailableSlots)
}

func TestSlotsReconciler_Reconcile_CompletedRollingRestartFallsBackToNormalMode(t *testing.T) {
	fixture, serverGroup, serverHost, restartState := newSlotsRollingRestartFixture(0, 3, 0)

	newServer := fixture.server(serverGroup, serverHost).
		players(0).
		createdAt(restartState.StartedAt.Time.Add(10 * time.Minute)).
		build()

	fixture.withServers(newServer)
	reconciler := fixture.reconcilerWithRollingRestart(&restartState)

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStop, 1)
	assert.Contains(t, plan.ServersToStop, newServer.ID.String())
	assert.Empty(t, plan.ServersToStart)
	assert.Len(t, plan.GroupDecisions, 1)
	assert.Equal(t, ReasonServerIdleTimeout, plan.GroupDecisions[0].ScaleDown.Reason)
	assert.Nil(t, plan.GroupDecisions[0].RollingRestart)
}

func TestSlotsReconciler_Reconcile_CompletedRollingRestartIgnoresOldCleanupServersForCompletion(t *testing.T) {
	fixture, serverGroup, serverHost, restartState := newSlotsRollingRestartFixture(1, 3, 0)

	newServer := fixture.server(serverGroup, serverHost).
		players(0).
		withMaxPlayers(100).
		createdAt(restartState.StartedAt.Time.Add(10 * time.Minute)).
		build()
	oldCleanupServer := fixture.server(serverGroup, serverHost).
		withState(util.ServerStateCleanup).
		withMaxPlayers(100).
		updatedAt(time.Now()).
		createdAt(restartState.StartedAt.Time.Add(-10 * time.Minute)).
		build()

	fixture.withServers(newServer, oldCleanupServer)
	reconciler := fixture.reconcilerWithRollingRestart(&restartState)

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStop)
	assert.Empty(t, plan.ServersToStart)
	assert.Len(t, plan.GroupDecisions, 1)
	assert.Nil(t, plan.GroupDecisions[0].RollingRestart)
}

func TestSlotsReconciler_Reconcile_RollingRestartStopsOldServerAtMinCapacity(t *testing.T) {
	fixture, serverGroup, serverHost, restartState := newSlotsRollingRestartFixture(1, 3, 60)

	oldServer := fixture.server(serverGroup, serverHost).
		players(0).
		withMaxPlayers(100).
		createdAt(restartState.StartedAt.Time.Add(-10 * time.Minute)).
		build()
	newServer := fixture.server(serverGroup, serverHost).
		players(0).
		withMaxPlayers(100).
		createdAt(restartState.StartedAt.Time.Add(10 * time.Minute)).
		build()

	fixture.withServers(oldServer, newServer)
	reconciler := fixture.reconcilerWithRollingRestart(&restartState)

	plan := reconciler.Reconcile()
	assert.Len(t, plan.ServersToStop, 1)
	assert.Contains(t, plan.ServersToStop, oldServer.ID.String())
	assert.Empty(t, plan.ServersToStart)
}

func TestSlotsReconciler_Reconcile_RollingRestartNoStopWhenBelowStopThreshold(t *testing.T) {
	fixture, serverGroup, serverHost, restartState := newSlotsRollingRestartFixture(1, 3, 170)

	oldServer := fixture.server(serverGroup, serverHost).
		players(0).
		withMaxPlayers(100).
		createdAt(restartState.StartedAt.Time.Add(-10 * time.Minute)).
		build()
	newServer := fixture.server(serverGroup, serverHost).
		players(0).
		withMaxPlayers(100).
		createdAt(restartState.StartedAt.Time.Add(10 * time.Minute)).
		build()

	fixture.withServers(oldServer, newServer)
	reconciler := fixture.reconcilerWithRollingRestart(&restartState)

	plan := reconciler.Reconcile()
	assert.Empty(t, plan.ServersToStop)
	assert.Len(t, plan.ServersToStart, 1)
}

func TestSlotsReconciler_Reconcile_ActiveRollingRestartReportsContext(t *testing.T) {
	fixture, serverGroup, serverHost, restartState := newSlotsRollingRestartFixture(1, 3, 10)

	oldServer := fixture.server(serverGroup, serverHost).
		players(0).
		createdAt(restartState.StartedAt.Time.Add(-10 * time.Minute)).
		build()
	newServer := fixture.server(serverGroup, serverHost).
		players(0).
		createdAt(restartState.StartedAt.Time.Add(10 * time.Minute)).
		build()

	fixture.withServers(oldServer, newServer)
	reconciler := fixture.reconcilerWithRollingRestart(&restartState)

	plan := reconciler.Reconcile()
	assert.Len(t, plan.GroupDecisions, 1)
	assert.NotNil(t, plan.GroupDecisions[0].RollingRestart)
	assert.Equal(t, restartState.StartedAt.Time, plan.GroupDecisions[0].RollingRestart.Timestamp)
	assert.Equal(t, 1, plan.GroupDecisions[0].RollingRestart.NewServersStarted)
	assert.Equal(t, 1, plan.GroupDecisions[0].RollingRestart.OldServersRemaining)
}
