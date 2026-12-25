package reconciliation

import (
	"context"
	"controller-v2/internal/allocation"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	planner "controller-v2/internal/reconciler"
	"controller-v2/internal/server"
	"fmt"
)

type startRequestStats struct {
	startRequestErrors      int
	missingHost             int
	missingPersistentServer int
	missingGroup            int
}

type startRequestSkipReason string

const (
	skipMissingHost             startRequestSkipReason = "missing_host"
	skipMissingPersistentServer startRequestSkipReason = "missing_persistent_server"
	skipMissingGroup            startRequestSkipReason = "missing_group"
)

func (r *Executor) allocateServers(networkInfo *util.NetworkInfo, serversToStart []allocation.ServerStartCandidate) ([]allocation.ServerAllocation, *allocation.Result) {
	assigner := allocation.NewServerAllocator(networkInfo)
	return assigner.AllocateServers(serverStartCandidatePointers(serversToStart))
}

func (r *Executor) registerServers(ctx context.Context, networkInfo *util.NetworkInfo, allocations []allocation.ServerAllocation) ([]*db.Server, error) {
	registerer := server.NewRegisterer(r.database.ServerRegistration, networkInfo.GetServers())
	return registerer.RegisterServers(ctx, allocations)
}

func (r *Executor) createStartRequests(networkInfo *util.NetworkInfo, servers []*db.Server, newlyRegisteredSet map[string]bool) ([]server.StartRequestAndHost, startRequestStats, []StartRequestInfo) {
	requestCreator := server.NewRequestCreator(networkInfo)
	requests := make([]server.StartRequestAndHost, 0, len(servers))
	requestInfos := make([]StartRequestInfo, 0, len(servers))
	stats := startRequestStats{}

	for _, serverToStart := range servers {
		request, reason, err := r.createSingleStartRequest(networkInfo, requestCreator, serverToStart)
		if err != nil {
			stats.startRequestErrors++
			continue
		}

		switch reason {
		case skipMissingHost:
			stats.missingHost++
			continue
		case skipMissingPersistentServer:
			stats.missingPersistentServer++
			continue
		case skipMissingGroup:
			stats.missingGroup++
			continue
		}

		if request != nil {
			requests = append(requests, *request)
			requestInfos = append(requestInfos, r.buildStartRequestInfo(networkInfo, serverToStart, newlyRegisteredSet))
		}
	}

	return requests, stats, requestInfos
}

func isNoopReconciliation(
	deletedCount int,
	plan *planner.ReconcilePlan,
	registeredServersCount int,
	requestCount int,
	requestStats startRequestStats,
) bool {
	if plan == nil {
		return false
	}

	if deletedCount > 0 ||
		len(plan.ServersToStart) > 0 ||
		len(plan.ServersToStop) > 0 ||
		hasGroupDecisionWithAction(plan.GroupDecisions) ||
		len(plan.PersistentDecisions) > 0 ||
		registeredServersCount > 0 ||
		requestCount > 0 {
		return false
	}

	return requestStats.startRequestErrors == 0 &&
		requestStats.missingHost == 0 &&
		requestStats.missingGroup == 0 &&
		requestStats.missingPersistentServer == 0
}

func hasGroupDecisionWithAction(decisions []planner.GroupDecision) bool {
	for _, decision := range decisions {
		if decision.HasDecision() {
			return true
		}
	}
	return false
}

func buildRegisteredServerSet(servers []*db.Server) map[string]bool {
	serverSet := make(map[string]bool, len(servers))
	for _, srv := range servers {
		serverSet[srv.ID.String()] = true
	}
	return serverSet
}

func (r *Executor) buildRegisteredServerInfos(networkInfo *util.NetworkInfo, servers []*db.Server) []RegisteredServerInfo {
	infos := make([]RegisteredServerInfo, 0, len(servers))
	for _, srv := range servers {
		groupName, persistentName := r.getServerSourceNames(networkInfo, srv)
		infos = append(infos, RegisteredServerInfo{
			ServerID:             srv.ID.String(),
			NumericalID:          srv.NumericalID,
			GroupName:            groupName,
			PersistentServerName: persistentName,
		})
	}
	return infos
}

func (r *Executor) buildStartRequestInfo(networkInfo *util.NetworkInfo, srv *db.Server, newlyRegisteredSet map[string]bool) StartRequestInfo {
	groupName, persistentName := r.getServerSourceNames(networkInfo, srv)
	return StartRequestInfo{
		ServerID:             srv.ID.String(),
		NumericalID:          srv.NumericalID,
		GroupName:            groupName,
		PersistentServerName: persistentName,
		RegisteredThisTick:   newlyRegisteredSet[srv.ID.String()],
	}
}

func (r *Executor) getServerSourceNames(networkInfo *util.NetworkInfo, srv *db.Server) (groupName, persistentServerName string) {
	if srv.PersistentServerID.Valid {
		if persistentServer := networkInfo.GetPersistentServerByID(srv.PersistentServerID); persistentServer != nil {
			return "", persistentServer.Name
		}
	} else {
		if group := networkInfo.GetGroupByID(networkInfo.GetGroups(), srv.ServerGroupID); group != nil {
			return group.Name, ""
		}
	}
	return "", ""
}

func (r *Executor) createSingleStartRequest(networkInfo *util.NetworkInfo, requestCreator *server.RequestCreator, serverToStart *db.Server) (*server.StartRequestAndHost, startRequestSkipReason, error) {
	host := networkInfo.GetHostByID(serverToStart.ServerhostID)
	if host == nil {
		return nil, skipMissingHost, nil
	}

	if serverToStart.PersistentServerID.Valid {
		request, err := r.createSingleStartRequestForPersistentServer(networkInfo, requestCreator, host, serverToStart)
		if err != nil {
			return nil, "", err
		}
		if request == nil {
			return nil, skipMissingPersistentServer, nil
		}
		return request, "", nil
	}

	request, err := r.createSingleStartRequestForGroup(networkInfo, requestCreator, host, serverToStart)
	if err != nil {
		return nil, "", err
	}
	if request == nil {
		return nil, skipMissingGroup, nil
	}
	return request, "", nil
}

func (r *Executor) createSingleStartRequestForPersistentServer(
	networkInfo *util.NetworkInfo,
	requestCreator *server.RequestCreator,
	host *db.Serverhost,
	serverToStart *db.Server,
) (*server.StartRequestAndHost, error) {
	persistentServer := networkInfo.GetPersistentServerByID(serverToStart.PersistentServerID)
	if persistentServer == nil {
		return nil, nil
	}

	startRequest, err := requestCreator.CreateStartRequestForPersistentServer(serverToStart, persistentServer)
	if err != nil {
		return nil, fmt.Errorf("failed to create start request for persistent server %s: %w", persistentServer.ID.String(), err)
	}

	return &server.StartRequestAndHost{
		Request: startRequest,
		Host:    host,
	}, nil
}

func (r *Executor) createSingleStartRequestForGroup(
	networkInfo *util.NetworkInfo,
	requestCreator *server.RequestCreator,
	host *db.Serverhost,
	serverToStart *db.Server,
) (*server.StartRequestAndHost, error) {
	group := networkInfo.GetGroupByID(networkInfo.GetGroups(), serverToStart.ServerGroupID)
	if group == nil {
		return nil, nil
	}

	startRequest, err := requestCreator.CreateStartRequestForGroup(serverToStart, group)
	if err != nil {
		return nil, fmt.Errorf("failed to create start request for server %s in group %s: %w", serverToStart.ID.String(), group.Name, err)
	}

	return &server.StartRequestAndHost{
		Request: startRequest,
		Host:    host,
	}, nil
}

// filterGroupDecisionsWithAction returns only group decisions that have at least one action.
func filterGroupDecisionsWithAction(decisions []planner.GroupDecision) []planner.GroupDecision {
	filtered := make([]planner.GroupDecision, 0, len(decisions))
	for _, decision := range decisions {
		if decision.HasDecision() {
			filtered = append(filtered, decision)
		}
	}
	return filtered
}
