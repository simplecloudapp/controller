package reconciler

import (
	"controller-v2/internal/allocation"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	serverconfig "controller-v2/internal/server/config"
)

// ServersReconciler plans group scaling based on effective server counts.
type ServersReconciler struct {
	group           db.ServerGroup
	servers         []util.ServerWithMetrics
	scalingConfig   ReconcileScalingConfig
	hostPreferences []allocation.HostPreference
}

// NewServersReconciler creates a count-based reconciler for one server group.
func NewServersReconciler(
	group db.ServerGroup,
	servers []util.ServerWithMetrics,
	scalingConfig ReconcileScalingConfig,
	hostPreferences []allocation.HostPreference,
) ServersReconciler {
	return ServersReconciler{
		group:           group,
		servers:         servers,
		scalingConfig:   scalingConfig,
		hostPreferences: hostPreferences,
	}
}

// Reconcile computes count-based scale-up actions for the group.
func (r *ServersReconciler) Reconcile() GroupReconcilePlan {
	scaleUpDecision, candidates := r.decideScaleUp()

	return GroupReconcilePlan{
		ServersToStart: candidates,
		Decision: GroupDecision{
			GroupID:     r.group.ID.String(),
			GroupName:   r.group.Name,
			ScalingMode: string(serverconfig.ScalingModeServers),
			ScaleUp:     scaleUpDecision,
			ScaleDown:   nil,
		},
	}
}

func (r *ServersReconciler) decideScaleUp() (*ScaleUpDecision, []allocation.ServerStartCandidate) {
	counts := CountServers(r.servers)

	if counts.Total >= r.scalingConfig.MaxServers {
		return nil, nil
	}

	serversToStart, reason := r.calculateServersToStart(counts)
	if serversToStart <= 0 {
		return nil, nil
	}

	return &ScaleUpDecision{
		ServersToStart: serversToStart,
		Reason:         reason,
		CurrentServers: counts.Total,
		MinServers:     r.scalingConfig.MinServers,
	}, r.buildStartCandidates(serversToStart)
}

func (r *ServersReconciler) calculateServersToStart(counts ServerCounts) (int, DecisionReason) {
	effectiveMinServers := r.calculateEffectiveMinServers(counts)
	serversToStart := r.scalingConfig.MinServers - effectiveMinServers

	if serversToStart <= 0 {
		return 0, ""
	}

	maxNewServers := r.scalingConfig.MaxServers - counts.Total
	if serversToStart > maxNewServers {
		serversToStart = maxNewServers
	}

	if serversToStart <= 0 {
		return 0, ""
	}

	return serversToStart, ReasonBelowMinServers
}

func (r *ServersReconciler) calculateEffectiveMinServers(counts ServerCounts) int {
	availableUnderThreshold := r.countAvailableServersUnderThreshold(counts)
	return availableUnderThreshold + counts.Starting + counts.Preparing + counts.Stopping + counts.RecentCleanup
}

func (r *ServersReconciler) countAvailableServersUnderThreshold(counts ServerCounts) int {
	if r.shouldIgnorePlayerThreshold() {
		return counts.Available
	}
	return r.countAvailableServersUnderPlayerThreshold()
}

func (r *ServersReconciler) countAvailableServersUnderPlayerThreshold() int {
	count := 0
	for _, server := range r.servers {
		if r.isServerUnderThreshold(server) {
			count++
		}
	}
	return count
}

func (r *ServersReconciler) shouldIgnorePlayerThreshold() bool {
	return r.scalingConfig.PlayerThreshold <= 0 || r.scalingConfig.PlayerThreshold >= 1
}

func (r *ServersReconciler) isServerUnderThreshold(server util.ServerWithMetrics) bool {
	if server.State != util.ServerStateAvailable || server.MaxPlayers <= 0 {
		return false
	}
	playerRatio := float64(server.Metrics.PlayerCount) / float64(server.MaxPlayers)
	return playerRatio < r.scalingConfig.PlayerThreshold
}

func (r *ServersReconciler) buildStartCandidates(count int) []allocation.ServerStartCandidate {
	candidates := make([]allocation.ServerStartCandidate, 0, count)

	for i := 0; i < count; i++ {
		candidates = append(candidates, r.newStartCandidate())
	}

	return candidates
}

func (r *ServersReconciler) newStartCandidate() allocation.ServerStartCandidate {
	return allocation.ServerStartCandidate{
		Priority:        int(r.group.Priority),
		IsPersistent:    false,
		HostPreferences: r.hostPreferences,
		MaxMemory:       r.group.MaxMemory,
		Group:           &r.group,
	}
}
