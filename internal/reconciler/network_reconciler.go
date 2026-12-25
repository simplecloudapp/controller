package reconciler

import (
	"bytes"
	"controller-v2/internal/allocation"
	"sort"

	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
)

// NetworkReconciler plans server actions for an entire network.
type NetworkReconciler struct {
	input NetworkReconcileInput
}

// NewNetworkReconciler creates a network reconciler from prepared input.
func NewNetworkReconciler(input NetworkReconcileInput) NetworkReconciler {
	return NetworkReconciler{
		input: input,
	}
}

type groupIDKey = [16]byte

// NetworkReconcileInput contains the network state and prepared group inputs to reconcile.
type NetworkReconcileInput struct {
	NetworkInfo *util.NetworkInfo
	Groups      []PreparedGroupReconcileInput
}

// PreparedGroupReconcileInput contains validated configuration for reconciling one group.
type PreparedGroupReconcileInput struct {
	Group           db.ServerGroup
	ScalingConfig   ReconcileScalingConfig
	HostPreferences []allocation.HostPreference
	RollingRestart  *db.RollingRestart
}

type span struct {
	start int
	count int
}

// sortByGroups sorts the servers slice in-place by ServerGroupID (valid first, then by UUID bytes)
// and returns a map from group UUID -> contiguous span within the slice.
func (r NetworkReconciler) sortByGroups() ([]util.ServerWithMetrics, map[groupIDKey]span) {
	servers := r.input.NetworkInfo.GetServersWithMetrics()

	sort.Slice(servers, func(i, j int) bool {
		vi := servers[i].ServerGroupID.Valid
		vj := servers[j].ServerGroupID.Valid
		if vi != vj {
			return vi && !vj
		}
		if !vi {
			return false
		}
		return bytes.Compare(servers[i].ServerGroupID.Bytes[:], servers[j].ServerGroupID.Bytes[:]) < 0
	})

	groupSpansByID := make(map[groupIDKey]span, len(r.input.Groups))
	i := 0
	for i < len(servers) {
		if !servers[i].ServerGroupID.Valid {
			break
		}
		k := servers[i].ServerGroupID.Bytes
		start := i
		i++
		for i < len(servers) &&
			servers[i].ServerGroupID.Valid &&
			servers[i].ServerGroupID.Bytes == k {
			i++
		}
		groupSpansByID[k] = span{start: start, count: i - start}
	}

	return servers, groupSpansByID
}

// Reconcile combines group and persistent-server actions into a network plan.
func (r NetworkReconciler) Reconcile() ReconcilePlan {
	var aggregatePlan ReconcilePlan

	groupPlans := r.reconcileGroups()
	for _, groupPlan := range groupPlans {
		aggregatePlan.ServersToStart = append(aggregatePlan.ServersToStart, groupPlan.ServersToStart...)
		aggregatePlan.ServersToStop = append(aggregatePlan.ServersToStop, groupPlan.ServersToStop...)
		aggregatePlan.GroupDecisions = append(aggregatePlan.GroupDecisions, groupPlan.Decision)
	}

	persistentServerResults := r.reconcilePersistentServers()
	for _, persistentServerResult := range persistentServerResults {
		aggregatePlan.ServersToStart = append(aggregatePlan.ServersToStart, persistentServerResult.ServersToStart...)
		aggregatePlan.ServersToStop = append(aggregatePlan.ServersToStop, persistentServerResult.ServersToStop...)
		if persistentServerResult.Decision != nil {
			aggregatePlan.PersistentDecisions = append(aggregatePlan.PersistentDecisions, *persistentServerResult.Decision)
		}
	}

	return aggregatePlan
}

func (r NetworkReconciler) reconcileGroups() []GroupReconcilePlan {
	servers, groupSpansByID := r.sortByGroups()
	groupPlans := make([]GroupReconcilePlan, 0, len(r.input.Groups))

	for _, groupInput := range r.input.Groups {
		sp, ok := groupSpansByID[groupInput.Group.ID.Bytes]

		var groupServers []util.ServerWithMetrics
		if ok && sp.count > 0 {
			groupServers = servers[sp.start : sp.start+sp.count]
		} else {
			groupServers = servers[:0]
		}

		groupPlans = append(groupPlans, r.reconcileServerGroup(groupInput, groupServers))
	}

	return groupPlans
}

func (r NetworkReconciler) reconcileServerGroup(groupInput PreparedGroupReconcileInput, servers []util.ServerWithMetrics) GroupReconcilePlan {
	group := groupInput.Group
	reconciler := NewGroupReconciler(
		group,
		servers,
		groupInput.ScalingConfig,
		groupInput.HostPreferences,
		groupInput.RollingRestart,
	)
	return reconciler.Reconcile()
}

func (r NetworkReconciler) reconcilePersistentServers() []PersistentServerReconcilePlan {
	persistentServers := r.input.NetworkInfo.GetPersistentServers()
	results := make([]PersistentServerReconcilePlan, 0, len(persistentServers))

	for _, persistentServer := range persistentServers {
		results = append(results, r.reconcilePersistentServer(persistentServer))
	}

	return results
}

func (r NetworkReconciler) reconcilePersistentServer(persistentServer db.PersistentServer) PersistentServerReconcilePlan {
	server := r.getServerForPersistentServer(persistentServer)
	reconciler := NewPersistentServerReconciler(persistentServer, server)
	return reconciler.Reconcile()
}

func (r NetworkReconciler) getServerForPersistentServer(persistentServer db.PersistentServer) *util.ServerWithMetrics {
	servers := r.input.NetworkInfo.GetServersWithMetrics()
	for i := range servers {
		s := &servers[i]
		if s.PersistentServerID.Valid && s.PersistentServerID == persistentServer.ID {
			return s
		}
	}
	return nil
}
