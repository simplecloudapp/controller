package reconciler

import (
	"controller-v2/internal/allocation"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	serverconfig "controller-v2/internal/server/config"
)

const (
	scaleDownSlotThresholdMultiplier = 1.5
)

// SlotsReconciler plans group scaling based on available player slots.
type SlotsReconciler struct {
	group           db.ServerGroup
	servers         []util.ServerWithMetrics
	scalingConfig   ReconcileScalingConfig
	hostPreferences []allocation.HostPreference
	rollingRestart  *db.RollingRestart
}

// NewSlotsReconciler creates a slot-based reconciler for one server group.
func NewSlotsReconciler(
	group db.ServerGroup,
	servers []util.ServerWithMetrics,
	scalingConfig ReconcileScalingConfig,
	hostPreferences []allocation.HostPreference,
	rollingRestart *db.RollingRestart,
) SlotsReconciler {
	return SlotsReconciler{
		group:           group,
		servers:         servers,
		scalingConfig:   scalingConfig,
		hostPreferences: hostPreferences,
		rollingRestart:  rollingRestart,
	}
}

// Reconcile computes slot-based scale actions, including rolling-restart actions.
func (r *SlotsReconciler) Reconcile() GroupReconcilePlan {
	restartState := r.activeRollingRestart()

	scaleDownDecision := r.decideScaleDown(restartState)
	scaleUpDecision, candidates := r.decideScaleUp(restartState)
	serversToStop := make([]string, 0, 1)
	if scaleDownDecision != nil {
		serversToStop = append(serversToStop, scaleDownDecision.ServerID)
	}

	return GroupReconcilePlan{
		ServersToStart: candidates,
		ServersToStop:  serversToStop,
		Decision: GroupDecision{
			GroupID:        r.group.ID.String(),
			GroupName:      r.group.Name,
			ScalingMode:    string(serverconfig.ScalingModeSlots),
			ScaleUp:        scaleUpDecision,
			ScaleDown:      scaleDownDecision,
			RollingRestart: r.buildRollingRestartInfo(restartState),
		},
	}
}

func (r *SlotsReconciler) activeRollingRestart() *db.RollingRestart {
	if r.rollingRestart == nil {
		return nil
	}
	if r.isRollingRestartComplete(r.rollingRestart) {
		return nil
	}
	return r.rollingRestart
}

func (r *SlotsReconciler) decideScaleUp(
	restartState *db.RollingRestart,
) (*ScaleUpDecision, []allocation.ServerStartCandidate) {
	totalServerCount := r.serverCountForStartDecision()
	if totalServerCount >= r.scalingConfig.MaxServers {
		return nil, nil
	}

	serversToStart, reason, availableSlots := r.determineServersToStartWithReason(restartState, totalServerCount)
	if serversToStart <= 0 {
		return nil, nil
	}

	return &ScaleUpDecision{
		ServersToStart: serversToStart,
		Reason:         reason,
		CurrentServers: totalServerCount,
		MinServers:     r.scalingConfig.MinServers,
		AvailableSlots: availableSlots,
		TargetSlots:    r.scalingConfig.AvailableSlots,
	}, r.buildServerCandidates(serversToStart)
}

func (r *SlotsReconciler) decideScaleDown(
	restartState *db.RollingRestart,
) *ScaleDownDecision {
	serverID, reason := r.findServerToStopWithReason(restartState)
	if serverID == "" {
		return nil
	}

	return &ScaleDownDecision{
		ServerID: serverID,
		Reason:   reason,
	}
}

func (r *SlotsReconciler) buildRollingRestartInfo(restartState *db.RollingRestart) *RollingRestartInfo {
	if restartState == nil {
		return nil
	}

	return &RollingRestartInfo{
		Timestamp:           restartState.StartedAt.Time,
		MaxConcurrent:       0,
		NewServersStarted:   r.countNewServers(restartState),
		OldServersRemaining: r.countOldServers(restartState),
	}
}

func (r *SlotsReconciler) determineServersToStartWithReason(
	restartState *db.RollingRestart,
	totalServerCount int,
) (int, DecisionReason, int) {
	if restartState != nil {
		return r.serversToStartDuringRollingRestartWithReason(restartState, totalServerCount)
	}
	return r.serversToStartNormalWithReason(totalServerCount)
}

func (r *SlotsReconciler) serversToStartNormalWithReason(totalServerCount int) (int, DecisionReason, int) {
	slots := r.slotsForStartDecision()
	if slots >= r.scalingConfig.AvailableSlots && totalServerCount >= r.scalingConfig.MinServers {
		return 0, "", slots
	}

	serversToStart, reason := r.calculateServersToStartWithReason(slots, totalServerCount, totalServerCount)
	return serversToStart, reason, slots
}

func (r *SlotsReconciler) serversToStartDuringRollingRestartWithReason(
	restartState *db.RollingRestart,
	totalServerCount int,
) (int, DecisionReason, int) {
	newServerCount := r.countNewServers(restartState)
	newSlots := r.projectedSlotsFromNewServers(restartState)
	serversToStart, reason := r.calculateServersToStartWithReason(newSlots, newServerCount, totalServerCount)
	return serversToStart, reason, newSlots
}

func (r *SlotsReconciler) calculateServersToStartWithReason(slots int, serverCountForMin int, totalServerCount int) (int, DecisionReason) {
	serversForSlots := r.capacityServerDeficit(slots)
	serversForMin := r.minServerDeficit(serverCountForMin)

	serversNeeded := 0
	reason := DecisionReason("")
	if serversForMin >= serversForSlots && serversForMin > 0 {
		serversNeeded = serversForMin
		reason = ReasonBelowMinServers
	} else if serversForSlots > 0 {
		serversNeeded = serversForSlots
		reason = ReasonBelowMinAvailableSlots
	}

	maxNewServers := r.scalingConfig.MaxServers - totalServerCount
	serversToStart := max(0, min(serversNeeded, maxNewServers))
	if serversToStart <= 0 {
		return 0, ""
	}

	return serversToStart, reason
}

func (r *SlotsReconciler) buildServerCandidates(count int) []allocation.ServerStartCandidate {
	candidates := make([]allocation.ServerStartCandidate, count)

	for i := range candidates {
		candidates[i] = allocation.ServerStartCandidate{
			Priority:        int(r.group.Priority),
			IsPersistent:    false,
			HostPreferences: r.hostPreferences,
			MaxMemory:       r.group.MaxMemory,
			Group:           &r.group,
		}
	}

	return candidates
}

func (r *SlotsReconciler) findServerToStopWithReason(
	restartState *db.RollingRestart,
) (string, DecisionReason) {
	availableServers := r.getAvailableServers()
	if !allServersHaveFreshMetrics(availableServers) {
		return "", ""
	}

	if restartState != nil {
		serverID := r.findOldServerToStop(availableServers, restartState)
		if serverID == "" {
			return "", ""
		}
		return serverID, ReasonRollingRestart
	}

	serverID := r.findServerForScaleDown(availableServers)
	if serverID == "" {
		return "", ""
	}
	return serverID, ReasonServerIdleTimeout
}

func allServersHaveFreshMetrics(servers []*util.ServerWithMetrics) bool {
	for _, server := range servers {
		if !server.MetricsFresh {
			return false
		}
	}
	return true
}

func (r *SlotsReconciler) findServerForScaleDown(servers []*util.ServerWithMetrics) string {
	if r.serverCountForStopDecision() <= r.scalingConfig.MinServers {
		return ""
	}

	return r.findStoppableServer(servers, func(*util.ServerWithMetrics) bool {
		return true
	})
}

func (r *SlotsReconciler) findOldServerToStop(
	servers []*util.ServerWithMetrics,
	restartState *db.RollingRestart,
) string {
	return r.findStoppableServer(servers, func(server *util.ServerWithMetrics) bool {
		return r.isOldServer(server, restartState)
	})
}

func (r *SlotsReconciler) findStoppableServer(
	servers []*util.ServerWithMetrics,
	filter func(*util.ServerWithMetrics) bool,
) string {
	ignorePlayers := r.scalingConfig.ScaleDown.IgnorePlayers
	for _, server := range servers {
		if !ignorePlayers && server.Metrics.PlayerCount > 0 {
			continue
		}
		if filter(server) && r.hasEnoughSlotsAfterStopping(server) {
			return server.ID.String()
		}
	}
	return ""
}

func (r *SlotsReconciler) hasEnoughSlotsAfterStopping(serverToStop *util.ServerWithMetrics) bool {
	// Subtract MaxPlayers, not (MaxPlayers - PlayerCount): stopping the server loses
	// its (MaxPlayers - PlayerCount) free slots, and its PlayerCount players get
	// redistributed to the remaining AVAILABLE servers, consuming that many free
	// slots there. The two terms sum to MaxPlayers.
	slotsAfterStop := r.slotsForStopDecision() - int(serverToStop.MaxPlayers)
	requiredSlots := int(float64(r.scalingConfig.AvailableSlots) * scaleDownSlotThresholdMultiplier)

	return slotsAfterStop >= requiredSlots
}

func (r *SlotsReconciler) getAvailableServers() []*util.ServerWithMetrics {
	var available []*util.ServerWithMetrics
	for i := range r.servers {
		if r.servers[i].State == util.ServerStateAvailable {
			available = append(available, &r.servers[i])
		}
	}
	return available
}

func (r *SlotsReconciler) isRollingRestartComplete(restartState *db.RollingRestart) bool {
	for _, server := range r.servers {
		if isTerminatingState(server.State) {
			continue
		}
		if r.isOldServer(&server, restartState) {
			return false
		}
	}
	return true
}

func (r *SlotsReconciler) countNewServers(restartState *db.RollingRestart) int {
	count := 0
	for _, server := range r.servers {
		if isTerminatingState(server.State) {
			continue
		}
		if r.isNewServer(server, restartState) {
			count++
		}
	}
	return count
}

func (r *SlotsReconciler) countOldServers(restartState *db.RollingRestart) int {
	count := 0
	for _, server := range r.servers {
		if isTerminatingState(server.State) {
			continue
		}
		if r.isOldServer(&server, restartState) {
			count++
		}
	}
	return count
}

func (r *SlotsReconciler) projectedSlotsFromNewServers(restartState *db.RollingRestart) int {
	slots := 0
	for _, server := range r.servers {
		if r.isNewServer(server, restartState) {
			slots += serverSlots(server)
		}
	}
	return slots
}

func (r *SlotsReconciler) capacityServerDeficit(currentSlots int) int {
	slotsNeeded := r.scalingConfig.AvailableSlots - currentSlots
	if slotsNeeded <= 0 {
		return 0
	}
	// The API requires max_players > 0, but the column has no CHECK; a stored
	// group without player capacity cannot be sized by slots, only by min_servers.
	if r.group.MaxPlayers <= 0 {
		return 0
	}
	return (slotsNeeded / int(r.group.MaxPlayers)) + 1
}

func (r *SlotsReconciler) minServerDeficit(currentServerCount int) int {
	if currentServerCount >= r.scalingConfig.MinServers {
		return 0
	}
	return r.scalingConfig.MinServers - currentServerCount
}

// slotsForStartDecision returns the slot count used to decide whether to start new servers.
// Includes live slots (AVAILABLE, STARTING, PREPARING) and slots still reserved by
// servers that are shutting down (STOPPING, recent CLEANUP) so we don't start a
// replacement before the previous server has released its resources.
func (r *SlotsReconciler) slotsForStartDecision() int {
	slots := 0
	for _, server := range r.servers {
		slots += serverSlots(server)
		if isShuttingDown(server) {
			slots += int(server.MaxPlayers)
		}
	}
	return slots
}

// slotsForStopDecision returns slots available right now from AVAILABLE servers only.
// Shutting-down servers are excluded since they are already releasing their slots.
func (r *SlotsReconciler) slotsForStopDecision() int {
	slots := 0
	for _, server := range r.servers {
		if server.State == util.ServerStateAvailable {
			slots += int(server.MaxPlayers) - int(server.Metrics.PlayerCount)
		}
	}
	return slots
}

// serverCountForStartDecision returns the server count used to decide whether to start new servers.
// Includes shutting-down servers (STOPPING, recent CLEANUP) so we don't start a replacement
// before the previous server has released its resources.
func (r *SlotsReconciler) serverCountForStartDecision() int {
	counts := CountServers(r.servers)
	return counts.Available + counts.Starting + counts.Preparing + counts.Stopping + counts.RecentCleanup
}

// serverCountForStopDecision returns the server count used to decide whether to stop a server.
// Excludes shutting-down servers since they are already going away.
func (r *SlotsReconciler) serverCountForStopDecision() int {
	counts := CountServers(r.servers)
	return counts.Available + counts.Starting + counts.Preparing
}

func serverSlots(server util.ServerWithMetrics) int {
	switch server.State {
	case util.ServerStateAvailable:
		if !server.MetricsFresh {
			return 0
		}
		return int(server.MaxPlayers) - int(server.Metrics.PlayerCount)
	case util.ServerStateStarting, util.ServerStatePreparing, util.ServerStateQueued:
		return int(server.MaxPlayers)
	default:
		return 0
	}
}

func isShuttingDown(server util.ServerWithMetrics) bool {
	return server.State == util.ServerStateStopping || IsRecentCleanup(server)
}

func isTerminatingState(state string) bool {
	return state == util.ServerStateStopped || state == util.ServerStateCleanup
}

func (r *SlotsReconciler) isNewServer(server util.ServerWithMetrics, restartState *db.RollingRestart) bool {
	return !server.CreatedAt.Time.Before(restartState.StartedAt.Time)
}

func (r *SlotsReconciler) isOldServer(server *util.ServerWithMetrics, restartState *db.RollingRestart) bool {
	return server.CreatedAt.Time.Before(restartState.StartedAt.Time)
}
