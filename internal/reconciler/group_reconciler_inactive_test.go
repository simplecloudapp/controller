package reconciler

import (
	"testing"

	"controller-v2/internal/network/util"

	"github.com/stretchr/testify/assert"
)

func TestInactiveGroupDoesNotRepeatStopForTerminalLifecycleStates(t *testing.T) {
	states := []string{
		util.ServerStateStopping,
		util.ServerStateStopped,
		util.ServerStateCleanup,
	}

	for _, state := range states {
		t.Run(state, func(t *testing.T) {
			fixture := newTestFixture("test-network")
			group := fixture.inactiveServerGroup(
				"lobby",
				newScalingConfig().mode("SERVERS").minServers(1).maxServers(1).build(),
			)
			host := fixture.defaultHost()
			available := fixture.server(group, host).build()
			alreadyHandled := fixture.server(group, host).withState(state).build()
			fixture.withServerGroups(group).withServers(available, alreadyHandled)

			plan := fixture.reconciler().Reconcile()

			assert.Equal(
				t,
				[]string{available.ID.String()},
				plan.ServersToStop,
				"an inactive group should stop only a server not already in a terminal lifecycle",
			)
		})
	}
}
