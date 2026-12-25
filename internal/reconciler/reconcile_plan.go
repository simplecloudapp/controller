package reconciler

import "controller-v2/internal/allocation"

// ReconcilePlan contains all server actions and decisions for a network.
type ReconcilePlan struct {
	ServersToStart      []allocation.ServerStartCandidate
	ServersToStop       []string
	GroupDecisions      []GroupDecision
	PersistentDecisions []PersistentDecision
}
