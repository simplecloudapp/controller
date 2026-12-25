package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/sync/errgroup"
)

// NetworkData holds resources fetched for a reconciliation tick and indexes them by network.
type NetworkData struct {
	ServerGroups       []db.ServerGroup
	Servers            []db.Server
	ServerHosts        []db.Serverhost
	Blueprints         []db.Blueprint
	PersistentServers  []db.PersistentServer
	ManualServerStarts []db.ManualServerStart
	RollingRestarts    []db.RollingRestart
	Plugins            []db.Plugin
	PluginAssignments  []db.PluginAssignment

	ServerGroupsByNetwork       map[pgtype.UUID][]db.ServerGroup
	ServersByNetwork            map[pgtype.UUID][]db.Server
	ServerHostsByNetwork        map[pgtype.UUID][]db.Serverhost
	BlueprintsByNetwork         map[pgtype.UUID][]db.Blueprint
	PersistentServersByNetwork  map[pgtype.UUID][]db.PersistentServer
	ManualServerStartsByNetwork map[pgtype.UUID][]db.ManualServerStart
	RollingRestartsByNetwork    map[pgtype.UUID][]db.RollingRestart
	PluginsByNetwork            map[pgtype.UUID][]db.Plugin
	PluginAssignmentsByNetwork  map[pgtype.UUID][]db.PluginAssignment
}

func fetchInto[T any](group *errgroup.Group, destination *[]T, fetch func() ([]T, error)) {
	group.Go(func() error {
		resources, err := fetch()
		if err != nil {
			return err
		}
		*destination = resources
		return nil
	})
}

func (r *Executor) fetchAllNetworkData(ctx context.Context, networks []db.McNetwork) (*NetworkData, error) {
	data := &NetworkData{}
	group, fetchCtx := errgroup.WithContext(ctx)

	fetchInto(group, &data.ServerGroups, func() ([]db.ServerGroup, error) {
		return r.fetchServerGroups(fetchCtx, networks)
	})
	fetchInto(group, &data.Servers, func() ([]db.Server, error) {
		return r.fetchServers(fetchCtx, networks)
	})
	fetchInto(group, &data.ServerHosts, func() ([]db.Serverhost, error) {
		return r.fetchServerHosts(fetchCtx, networks)
	})
	fetchInto(group, &data.Blueprints, func() ([]db.Blueprint, error) {
		return r.fetchBlueprints(fetchCtx, networks)
	})
	fetchInto(group, &data.PersistentServers, func() ([]db.PersistentServer, error) {
		return r.fetchPersistentServers(fetchCtx, networks)
	})
	fetchInto(group, &data.ManualServerStarts, func() ([]db.ManualServerStart, error) {
		return r.fetchManualServerStarts(fetchCtx, networks)
	})
	fetchInto(group, &data.RollingRestarts, func() ([]db.RollingRestart, error) {
		return r.fetchRollingRestarts(fetchCtx, networks)
	})
	fetchInto(group, &data.Plugins, func() ([]db.Plugin, error) {
		return r.fetchPlugins(fetchCtx, networks)
	})
	fetchInto(group, &data.PluginAssignments, func() ([]db.PluginAssignment, error) {
		return r.fetchPluginAssignments(fetchCtx, networks)
	})

	if err := group.Wait(); err != nil {
		return nil, fmt.Errorf("failed to fetch network data: [%w]", err)
	}

	data.ServerGroupsByNetwork = indexByNetwork(data.ServerGroups, serverGroupNetworkID)
	data.ServersByNetwork = indexByNetwork(data.Servers, serverNetworkID)
	data.ServerHostsByNetwork = indexByNetwork(data.ServerHosts, serverHostNetworkID)
	data.BlueprintsByNetwork = indexByNetwork(data.Blueprints, blueprintNetworkID)
	data.PersistentServersByNetwork = indexByNetwork(data.PersistentServers, persistentServerNetworkID)
	data.ManualServerStartsByNetwork = indexByNetwork(data.ManualServerStarts, manualServerStartNetworkID)
	data.RollingRestartsByNetwork = indexByNetwork(data.RollingRestarts, rollingRestartNetworkID)
	data.PluginsByNetwork = indexByNetwork(data.Plugins, pluginNetworkID)
	data.PluginAssignmentsByNetwork = indexByNetwork(data.PluginAssignments, pluginAssignmentNetworkID)

	return data, nil
}

func (r *Executor) createNetworkInfo(ctx context.Context, network db.McNetwork, data *NetworkData) (*util.NetworkInfo, error) {
	snapshotAt := time.Now()
	metrics, err := r.addMetricsToServersAt(ctx, data.ServersByNetwork[network.ID], snapshotAt)
	if err != nil {
		return nil, err
	}

	return util.NewNetworkInfo(
		network,
		metrics,
		data.ServerGroupsByNetwork[network.ID],
		data.ServerHostsByNetwork[network.ID],
		data.BlueprintsByNetwork[network.ID],
		data.PersistentServersByNetwork[network.ID],
		data.ManualServerStartsByNetwork[network.ID],
		data.PluginsByNetwork[network.ID],
		data.PluginAssignmentsByNetwork[network.ID],
		data.RollingRestartsByNetwork[network.ID],
	), nil
}

func (r *Executor) addMetricsToServersAt(
	ctx context.Context,
	networkServers []db.Server,
	snapshotAt time.Time,
) ([]util.ServerWithMetrics, error) {
	servers := make([]util.ServerWithMetrics, 0, len(networkServers))
	for _, server := range networkServers {
		metrics, err := r.metricsStore.GetServerMetrics(ctx, server.ID.String())
		if err != nil && !errors.Is(err, cache.ErrKeyNotFound) {
			return nil, fmt.Errorf("failed to get metrics for server %s: %w", server.ID.String(), err)
		}
		servers = append(servers, util.NewServerWithMetrics(&server, metrics, snapshotAt))
	}
	return servers, nil
}

func indexByNetwork[T any](items []T, getNetworkID func(T) pgtype.UUID) map[pgtype.UUID][]T {
	index := make(map[pgtype.UUID][]T)
	for _, item := range items {
		networkID := getNetworkID(item)
		index[networkID] = append(index[networkID], item)
	}
	return index
}

func serverGroupNetworkID(group db.ServerGroup) pgtype.UUID { return group.McNetworkID }
func serverNetworkID(server db.Server) pgtype.UUID          { return server.McNetworkID }
func serverHostNetworkID(host db.Serverhost) pgtype.UUID    { return host.McNetworkID }
func blueprintNetworkID(blueprint db.Blueprint) pgtype.UUID { return blueprint.McNetworkID }
func persistentServerNetworkID(server db.PersistentServer) pgtype.UUID {
	return server.McNetworkID
}

func manualServerStartNetworkID(start db.ManualServerStart) pgtype.UUID { return start.McNetworkID }
func rollingRestartNetworkID(restart db.RollingRestart) pgtype.UUID     { return restart.McNetworkID }
func pluginNetworkID(plugin db.Plugin) pgtype.UUID                      { return plugin.McNetworkID }
func pluginAssignmentNetworkID(assignment db.PluginAssignment) pgtype.UUID {
	return assignment.McNetworkID
}

func fetchNetworkResources[T any](
	ctx context.Context,
	networks []db.McNetwork,
	fetch func(context.Context, []pgtype.UUID) ([]T, error),
	resourceName string,
) ([]T, error) {
	networkIDs := make([]pgtype.UUID, len(networks))
	for i, network := range networks {
		networkIDs[i] = network.ID
	}

	resources, err := fetch(ctx, networkIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch %s for %d networks: %w", resourceName, len(networks), err)
	}
	return resources, nil
}

func (r *Executor) fetchServerGroups(ctx context.Context, networks []db.McNetwork) ([]db.ServerGroup, error) {
	return fetchNetworkResources(ctx, networks, r.database.NetworkData.GetServerGroupsForNetworks, "server groups")
}

func (r *Executor) fetchServers(ctx context.Context, networks []db.McNetwork) ([]db.Server, error) {
	return fetchNetworkResources(ctx, networks, r.database.NetworkData.GetServersForNetworks, "servers")
}

func (r *Executor) fetchServerHosts(ctx context.Context, networks []db.McNetwork) ([]db.Serverhost, error) {
	return fetchNetworkResources(ctx, networks, r.database.NetworkData.GetServerHostsForNetworks, "server hosts")
}

func (r *Executor) fetchBlueprints(ctx context.Context, networks []db.McNetwork) ([]db.Blueprint, error) {
	return fetchNetworkResources(ctx, networks, r.database.NetworkData.GetBlueprintsForNetworks, "blueprints")
}

func (r *Executor) fetchPersistentServers(ctx context.Context, networks []db.McNetwork) ([]db.PersistentServer, error) {
	return fetchNetworkResources(ctx, networks, r.database.NetworkData.GetPersistentServersForNetworks, "persistent servers")
}

func (r *Executor) fetchManualServerStarts(ctx context.Context, networks []db.McNetwork) ([]db.ManualServerStart, error) {
	return fetchNetworkResources(ctx, networks, r.database.NetworkData.GetManualServerStartsForNetworks, "manual server starts")
}

func (r *Executor) fetchPlugins(ctx context.Context, networks []db.McNetwork) ([]db.Plugin, error) {
	return fetchNetworkResources(ctx, networks, r.database.NetworkData.GetPluginsForNetworks, "plugins")
}

func (r *Executor) fetchPluginAssignments(ctx context.Context, networks []db.McNetwork) ([]db.PluginAssignment, error) {
	return fetchNetworkResources(ctx, networks, r.database.NetworkData.GetPluginAssignmentsForNetworks, "plugin assignments")
}

func (r *Executor) fetchRollingRestarts(ctx context.Context, networks []db.McNetwork) ([]db.RollingRestart, error) {
	return fetchNetworkResources(ctx, networks, r.database.NetworkData.GetRollingRestartsForNetworks, "rolling restarts")
}
