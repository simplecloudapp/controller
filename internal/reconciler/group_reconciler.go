package reconciler

import (
	"controller-v2/internal/allocation"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
)

// GroupReconciler plans scaling actions for one server group.
type GroupReconciler struct {
	group           db.ServerGroup
	servers         []util.ServerWithMetrics
	scalingConfig   ReconcileScalingConfig
	hostPreferences []allocation.HostPreference
	rollingRestart  *db.RollingRestart
}

// NewGroupReconciler creates a reconciler for a server group and its current servers.
func NewGroupReconciler(
	group db.ServerGroup,
	servers []util.ServerWithMetrics,
	scalingConfig ReconcileScalingConfig,
	hostPreferences []allocation.HostPreference,
	rollingRestart *db.RollingRestart,
) GroupReconciler {
	return GroupReconciler{
		group:           group,
		servers:         servers,
		scalingConfig:   scalingConfig,
		hostPreferences: hostPreferences,
		rollingRestart:  rollingRestart,
	}
}

// Reconcile computes the server actions required for the group.
func (r *GroupReconciler) Reconcile() GroupReconcilePlan {
	scalingModeForOutput := r.scalingConfig.Mode.String()

	if !r.group.Active {
		serversToStop := make([]string, 0, len(r.servers))
		for _, srv := range r.servers {
			if shouldStopInactiveServer(srv.State) {
				serversToStop = append(serversToStop, srv.ID.String())
			}
		}

		var scaleDownDecision *ScaleDownDecision
		if len(serversToStop) > 0 {
			scaleDownDecision = &ScaleDownDecision{
				ServerID: serversToStop[0],
				Reason:   ReasonGroupInactive,
			}
		}

		return GroupReconcilePlan{
			ServersToStop: serversToStop,
			Decision: GroupDecision{
				GroupID:     r.group.ID.String(),
				GroupName:   r.group.Name,
				ScalingMode: scalingModeForOutput,
				ScaleDown:   scaleDownDecision,
			},
		}
	}

	if r.scalingConfig.Mode == ReconcileScalingModeSlots {
		return r.reconcileSlots()
	}
	return r.reconcileServers()
}

func shouldStopInactiveServer(state string) bool {
	switch state {
	case util.ServerStateStopping, util.ServerStateStopped, util.ServerStateCleanup:
		return false
	default:
		return true
	}
}

func (r *GroupReconciler) reconcileSlots() GroupReconcilePlan {
	slotsReconciler := NewSlotsReconciler(r.group, r.servers, r.scalingConfig, r.hostPreferences, r.rollingRestart)
	return slotsReconciler.Reconcile()
}

func (r *GroupReconciler) reconcileServers() GroupReconcilePlan {
	serversReconciler := NewServersReconciler(r.group, r.servers, r.scalingConfig, r.hostPreferences)
	return serversReconciler.Reconcile()
}
