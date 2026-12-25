package reconciler

import "controller-v2/internal/allocation"

// GroupReconcilePlan contains the server actions and decision for one group.
type GroupReconcilePlan struct {
	ServersToStart []allocation.ServerStartCandidate
	ServersToStop  []string
	Decision       GroupDecision
}

// PersistentServerReconcilePlan contains the action and optional decision for one persistent server.
type PersistentServerReconcilePlan struct {
	ServersToStart []allocation.ServerStartCandidate
	ServersToStop  []string
	Decision       *PersistentDecision
}
