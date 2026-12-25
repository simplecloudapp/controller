package reconciler

import (
	"controller-v2/internal/allocation"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
)

// PersistentServerReconciler plans actions for one persistent server.
type PersistentServerReconciler struct {
	persistentServer db.PersistentServer
	server           *util.ServerWithMetrics
}

// NewPersistentServerReconciler creates a reconciler for a persistent-server definition and its current instance.
func NewPersistentServerReconciler(
	persistentServer db.PersistentServer,
	server *util.ServerWithMetrics,
) *PersistentServerReconciler {
	return &PersistentServerReconciler{
		persistentServer: persistentServer,
		server:           server,
	}
}

// Reconcile computes the action required to match the persistent server's active state.
func (r *PersistentServerReconciler) Reconcile() PersistentServerReconcilePlan {
	decision := r.decide()
	if decision == nil {
		return PersistentServerReconcilePlan{}
	}

	if decision.Action == "start" {
		candidate := r.createStartCandidate()
		return PersistentServerReconcilePlan{
			ServersToStart: []allocation.ServerStartCandidate{candidate},
			Decision:       decision,
		}
	}

	return PersistentServerReconcilePlan{
		ServersToStop: []string{r.server.ID.String()},
		Decision:      decision,
	}
}

// decide determines if action is needed for this persistent server.
// Returns nil if no action is needed.
func (r *PersistentServerReconciler) decide() *PersistentDecision {
	if r.persistentServer.Active && r.server == nil {
		return &PersistentDecision{
			PersistentServerID:   r.persistentServer.ID.String(),
			PersistentServerName: r.persistentServer.Name,
			Action:               "start",
			Reason:               ReasonPersistentNotRunning,
		}
	}

	if !r.persistentServer.Active && r.server != nil {
		return &PersistentDecision{
			PersistentServerID:   r.persistentServer.ID.String(),
			PersistentServerName: r.persistentServer.Name,
			Action:               "stop",
			Reason:               ReasonPersistentInactive,
		}
	}

	return nil
}

func (r *PersistentServerReconciler) createStartCandidate() allocation.ServerStartCandidate {
	hostPreferences := r.createHostPreferences()
	return allocation.ServerStartCandidate{
		Priority:         int(r.persistentServer.Priority),
		IsPersistent:     true,
		PersistentServer: &r.persistentServer,
		MaxMemory:        r.persistentServer.MaxMemory,
		HostPreferences:  hostPreferences,
	}
}

func (r *PersistentServerReconciler) createHostPreferences() []allocation.HostPreference {
	targetServerHostID := r.persistentServer.ServerhostID
	return []allocation.HostPreference{
		{
			HostID:   targetServerHostID.String(),
			Priority: 0,
		},
	}
}
