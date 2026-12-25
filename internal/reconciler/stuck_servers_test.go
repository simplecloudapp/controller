package reconciler

import (
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
)

var stuckServersNow = time.Date(2026, time.November, 9, 12, 0, 0, 0, time.UTC)

func serverInStateSince(state string, since time.Time) util.ServerWithMetrics {
	return util.ServerWithMetrics{Server: &db.Server{
		State:     state,
		UpdatedAt: pgtype.Timestamptz{Time: since, Valid: true},
	}}
}

func TestSelectStuckServersSelectsEveryTransitionalStatePastTheTimeout(t *testing.T) {
	pastTimeout := stuckServersNow.Add(-StuckServerTimeout - time.Second)
	transitionalStates := []string{
		util.ServerStateQueued,
		util.ServerStatePreparing,
		util.ServerStateStarting,
		util.ServerStateStopping,
		util.ServerStateCleanup,
	}
	for _, state := range transitionalStates {
		t.Run(state, func(t *testing.T) {
			server := serverInStateSince(state, pastTimeout)

			stuck := SelectStuckServers([]util.ServerWithMetrics{server}, stuckServersNow)

			assert.Equal(t, []util.ServerWithMetrics{server}, stuck)
		})
	}
}

func TestSelectStuckServersKeepsRunningAndStoppedServers(t *testing.T) {
	longAgo := stuckServersNow.Add(-24 * time.Hour)
	servers := []util.ServerWithMetrics{
		serverInStateSince(util.ServerStateAvailable, longAgo),
		serverInStateSince(util.ServerStateIngame, longAgo),
		serverInStateSince(util.ServerStateStopped, longAgo),
	}

	assert.Empty(t, SelectStuckServers(servers, stuckServersNow))
}

func TestSelectStuckServersKeepsServersAtTheTimeout(t *testing.T) {
	server := serverInStateSince(util.ServerStateStarting, stuckServersNow.Add(-StuckServerTimeout))

	assert.Empty(t, SelectStuckServers([]util.ServerWithMetrics{server}, stuckServersNow))
}
