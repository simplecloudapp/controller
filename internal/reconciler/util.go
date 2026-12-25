package reconciler

import (
	"controller-v2/internal/network/util"
	"time"
)

const cleanupGracePeriod = 4 * time.Second

// ServerCounts holds counts of servers in various states.
// Not all fields are used by all reconcilers.
type ServerCounts struct {
	Available     int
	Starting      int
	Preparing     int
	Ingame        int
	Stopping      int
	RecentCleanup int
	Total         int
}

// CountServers returns raw server counts by state.
// Total includes Available, Starting, Preparing, Ingame, and Stopping (not RecentCleanup).
// Callers should adjust totals based on their needs (e.g., adding RecentCleanup).
func CountServers(servers []util.ServerWithMetrics) ServerCounts {
	counts := ServerCounts{}

	for _, server := range servers {
		switch server.State {
		case util.ServerStateAvailable:
			counts.Available++
		case util.ServerStateStarting:
			counts.Starting++
		case util.ServerStatePreparing, util.ServerStateQueued:
			counts.Preparing++
		case util.ServerStateIngame:
			counts.Ingame++
		case util.ServerStateStopping:
			counts.Stopping++
		case util.ServerStateCleanup:
			if IsRecentCleanup(server) {
				counts.RecentCleanup++
			}
		}
	}

	counts.Total = counts.Available + counts.Starting + counts.Preparing + counts.Ingame + counts.Stopping
	return counts
}

// IsRecentCleanup returns true if the server is in cleanup state and was updated recently.
func IsRecentCleanup(server util.ServerWithMetrics) bool {
	return server.State == util.ServerStateCleanup &&
		time.Since(server.UpdatedAt.Time) < cleanupGracePeriod
}
