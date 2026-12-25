package reconciler

import (
	"time"

	"controller-v2/internal/network/util"
)

// StuckServerTimeout is how long a server may stay unchanged in a
// transitional state, one it normally leaves within minutes. PREPARING,
// STOPPING and CLEANUP end only with an event the serverhost sends once, so a
// lost event leaves the server there for good. QUEUED and STARTING stay when
// the start is never accepted or the server never answers its ping. The
// timeout must stay above the slowest real start: a server past it is
// deleted, and its serverhost then stops it.
const StuckServerTimeout = 15 * time.Minute

// SelectStuckServers returns the servers in a transitional state (QUEUED,
// PREPARING, STARTING, STOPPING or CLEANUP) whose row is unchanged for longer
// than StuckServerTimeout. Any update resets the time, also one that keeps the
// state, such as new properties.
func SelectStuckServers(servers []util.ServerWithMetrics, now time.Time) []util.ServerWithMetrics {
	stuck := make([]util.ServerWithMetrics, 0)
	for _, server := range servers {
		sinceLastUpdate := now.Sub(server.UpdatedAt.Time)
		if isTransitionalState(server.State) && sinceLastUpdate > StuckServerTimeout {
			stuck = append(stuck, server)
		}
	}
	return stuck
}

func isTransitionalState(state string) bool {
	switch state {
	case util.ServerStateQueued,
		util.ServerStatePreparing,
		util.ServerStateStarting,
		util.ServerStateStopping,
		util.ServerStateCleanup:
		return true
	default:
		return false
	}
}
