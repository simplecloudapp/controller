package reconciler

import (
	"controller-v2/internal/models"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServersReconciler_Reconcile_UsesGroupPriorityWhenSet(t *testing.T) {
	fixture := newTestFixture("priority-network")
	host := fixture.defaultHost()
	host.HostName = "host-a"
	fixture.withServerHosts(host)
	group := fixture.serversGroup("lobby", 1, 3, 0.8, "5m")
	group.Priority = 42

	deploymentConfig, err := json.Marshal(models.DeploymentConfig{
		Strategy: "whitelist",
		Hosts: []models.DeploymentHost{
			{Name: host.HostName, Priority: 7},
		},
	})
	require.NoError(t, err)
	group.DeploymentConfig = deploymentConfig

	fixture.withServerGroups(group)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.NotEmpty(t, plan.ServersToStart)
	assert.Equal(t, 42, plan.ServersToStart[0].Priority)
}

func TestSlotsReconciler_Reconcile_UsesGroupPriorityWhenSet(t *testing.T) {
	fixture := newTestFixture("priority-network")
	host := fixture.defaultHost()
	host.HostName = "host-c"
	fixture.withServerHosts(host)
	group := fixture.slotsGroup("lobby", 2, 3, 40, "5m")
	group.Priority = 33

	deploymentConfig, err := json.Marshal(models.DeploymentConfig{
		Strategy: "whitelist",
		Hosts: []models.DeploymentHost{
			{Name: host.HostName, Priority: 7},
		},
	})
	require.NoError(t, err)
	group.DeploymentConfig = deploymentConfig

	fixture.withServerGroups(group)
	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.NotEmpty(t, plan.ServersToStart)
	for _, candidate := range plan.ServersToStart {
		assert.Equal(t, 33, candidate.Priority)
	}
}

func TestPersistentServerReconciler_Reconcile_UsesPersistentPriorityWhenSet(t *testing.T) {
	fixture := newTestFixture("priority-network")
	persistent := fixture.persistentServer(fixture.defaultHost(), "persistent-lobby", true)
	persistent.Priority = 21
	fixture.withPersistentServers(persistent)

	reconciler := fixture.reconciler()

	plan := reconciler.Reconcile()
	assert.NotEmpty(t, plan.ServersToStart)
	for _, candidate := range plan.ServersToStart {
		assert.Equal(t, 21, candidate.Priority)
	}
}
