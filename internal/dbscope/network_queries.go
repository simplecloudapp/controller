// Package dbscope contains network-scoped database query helpers.
package dbscope

import (
	"context"
	"errors"
	"fmt"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

const serverStatusSnapshotCacheTTL = 30 * time.Second

type executor interface {
	Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error)
	Query(context.Context, string, ...interface{}) (pgx.Rows, error)
	QueryRow(context.Context, string, ...interface{}) pgx.Row
}

// NetworkQueries binds data access to a single network.
// All methods force mc_network_id to this scope to prevent cross-network access.
type NetworkQueries struct {
	executor                  executor
	networkID                 pgtype.UUID
	serverStatusSnapshotCache cache.Store
}

// NewNetworkQueries binds queries to networkID.
func NewNetworkQueries(executor executor, networkID pgtype.UUID) NetworkQueries {
	return NewNetworkQueriesWithServerStatusSnapshotCache(executor, networkID, nil)
}

// NewNetworkQueriesWithServerStatusSnapshotCache binds cached queries to networkID.
func NewNetworkQueriesWithServerStatusSnapshotCache(executor executor, networkID pgtype.UUID, serverStatusSnapshotCache cache.Store) NetworkQueries {
	return NetworkQueries{
		executor:                  executor,
		networkID:                 networkID,
		serverStatusSnapshotCache: serverStatusSnapshotCache,
	}
}

// NetworkID returns the network that scopes all queries.
func (s NetworkQueries) NetworkID() pgtype.UUID {
	return s.networkID
}

// WithExecutor returns a copy that uses executor while retaining its network scope.
func (s NetworkQueries) WithExecutor(executor executor) NetworkQueries {
	s.executor = executor
	return s
}

// GetServer returns a server by ID within this network.
func (s NetworkQueries) GetServer(ctx context.Context, id pgtype.UUID) (db.Server, error) {
	return db.New(s.executor).GetServerByUniqueIdAndNetwork(ctx, db.GetServerByUniqueIdAndNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetServerForUpdate locks the server until the current transaction ends.
func (s NetworkQueries) GetServerForUpdate(ctx context.Context, id pgtype.UUID) (db.Server, error) {
	return db.New(s.executor).GetServerByUniqueIdAndNetworkForUpdate(ctx, db.GetServerByUniqueIdAndNetworkForUpdateParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetActiveServers returns the active servers in this network.
func (s NetworkQueries) GetActiveServers(ctx context.Context) ([]db.Server, error) {
	return db.New(s.executor).GetActiveServersForNetwork(ctx, s.networkID)
}

// GetNetwork returns the network that scopes these queries.
func (s NetworkQueries) GetNetwork(ctx context.Context) (db.McNetwork, error) {
	return db.New(s.executor).GetMcNetworkById(ctx, s.networkID)
}

// GetServerStatusSnapshot returns a server status snapshot, using the cache when available.
func (s NetworkQueries) GetServerStatusSnapshot(ctx context.Context, id pgtype.UUID) (db.GetServerStatusSnapshotByIDAndNetworkRow, error) {
	if s.serverStatusSnapshotCache != nil {
		var cached db.GetServerStatusSnapshotByIDAndNetworkRow
		if err := s.serverStatusSnapshotCache.Get(ctx, s.serverStatusSnapshotCacheKey(id), &cached); err == nil {
			return cached, nil
		}
	}

	snapshot, err := s.GetServerStatusSnapshotFresh(ctx, id)
	if err != nil {
		return db.GetServerStatusSnapshotByIDAndNetworkRow{}, err
	}

	s.cacheServerStatusSnapshot(ctx, id, snapshot)

	return snapshot, nil
}

// GetServerStatusSnapshotFresh returns a server status snapshot without consulting the cache.
func (s NetworkQueries) GetServerStatusSnapshotFresh(ctx context.Context, id pgtype.UUID) (db.GetServerStatusSnapshotByIDAndNetworkRow, error) {
	snapshot, err := db.New(s.executor).GetServerStatusSnapshotByIDAndNetwork(ctx, db.GetServerStatusSnapshotByIDAndNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
	if err != nil {
		return db.GetServerStatusSnapshotByIDAndNetworkRow{}, err
	}

	return snapshot, nil
}

func (s NetworkQueries) cacheServerStatusSnapshot(ctx context.Context, id pgtype.UUID, snapshot db.GetServerStatusSnapshotByIDAndNetworkRow) {
	if s.serverStatusSnapshotCache == nil || !isCacheableServerStatusSnapshot(snapshot.State) {
		return
	}
	_ = s.serverStatusSnapshotCache.Set(ctx, s.serverStatusSnapshotCacheKey(id), snapshot, serverStatusSnapshotCacheTTL)
}

func isCacheableServerStatusSnapshot(state string) bool {
	return state != util.ServerStateQueued && state != util.ServerStatePreparing
}

// GetServerWithDetails returns a server and its related details within this network.
func (s NetworkQueries) GetServerWithDetails(ctx context.Context, id pgtype.UUID) (db.GetServerWithDetailsByNetworkRow, error) {
	return db.New(s.executor).GetServerWithDetailsByNetwork(ctx, db.GetServerWithDetailsByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// UpdateServerState changes a server's state and invalidates its cached status snapshot.
func (s NetworkQueries) UpdateServerState(ctx context.Context, id pgtype.UUID, state string) error {
	if err := db.New(s.executor).UpdateServerStateByNetwork(ctx, db.UpdateServerStateByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
		State:       state,
	}); err != nil {
		return err
	}
	s.invalidateServerStatusSnapshot(ctx, id)
	return nil
}

// UpdateServerCloudAPIVersion saves which cloud-api version a server runs.
func (s NetworkQueries) UpdateServerCloudAPIVersion(ctx context.Context, id pgtype.UUID, version string) error {
	return db.New(s.executor).UpdateServerCloudAPIVersionByNetwork(ctx, db.UpdateServerCloudAPIVersionByNetworkParams{
		ID:              id,
		McNetworkID:     s.networkID,
		CloudApiVersion: version,
	})
}

// TransitionServerQueuedToPreparing records an accepted start only while the server is queued.
func (s NetworkQueries) TransitionServerQueuedToPreparing(ctx context.Context, id pgtype.UUID) (bool, error) {
	rowsAffected, err := db.New(s.executor).TransitionServerQueuedToPreparingByNetwork(ctx, db.TransitionServerQueuedToPreparingByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
	if err != nil {
		return false, err
	}
	if rowsAffected > 0 {
		s.invalidateServerStatusSnapshot(ctx, id)
	}
	return rowsAffected > 0, nil
}

// TransitionServerStartingToAvailable atomically transitions a starting server to available.
func (s NetworkQueries) TransitionServerStartingToAvailable(ctx context.Context, id pgtype.UUID) (bool, error) {
	rowsAffected, err := db.New(s.executor).TransitionServerStartingToAvailableByNetwork(ctx, db.TransitionServerStartingToAvailableByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
	if err != nil {
		return false, err
	}
	s.invalidateServerStatusSnapshot(ctx, id)
	return rowsAffected > 0, nil
}

// TransitionServerToStopping atomically marks an eligible server as stopping.
func (s NetworkQueries) TransitionServerToStopping(ctx context.Context, id pgtype.UUID) (bool, error) {
	transitioned, err := s.TransitionServerToStoppingWithoutCacheInvalidation(ctx, id)
	if err != nil {
		return false, err
	}
	s.invalidateServerStatusSnapshot(ctx, id)
	return transitioned, nil
}

// TransitionServerToStoppingWithoutCacheInvalidation atomically marks an
// eligible server as stopping without touching the status cache. Callers in a
// transaction invalidate the snapshot after commit, so no cache I/O runs
// while the transaction holds the row lock.
func (s NetworkQueries) TransitionServerToStoppingWithoutCacheInvalidation(ctx context.Context, id pgtype.UUID) (bool, error) {
	rowsAffected, err := db.New(s.executor).TransitionServerToStoppingByNetwork(ctx, db.TransitionServerToStoppingByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
	if err != nil {
		return false, err
	}
	return rowsAffected > 0, nil
}

// UpdateServerToStarting atomically records a server's address and marks an early-state server as starting.
func (s NetworkQueries) UpdateServerToStarting(
	ctx context.Context,
	id pgtype.UUID,
	ip pgtype.Text,
	port pgtype.Int8,
) (db.Server, bool, error) {
	server, err := db.New(s.executor).UpdateServerToStartingByNetwork(ctx, db.UpdateServerToStartingByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
		Ip:          ip,
		Port:        port,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.Server{}, false, nil
	}
	if err != nil {
		return db.Server{}, false, err
	}
	s.invalidateServerStatusSnapshot(ctx, id)
	return server, true, nil
}

// UpdateServerProperties replaces a server's serialized properties.
func (s NetworkQueries) UpdateServerProperties(ctx context.Context, id pgtype.UUID, properties []byte) error {
	return db.New(s.executor).UpdateServerPropertiesByNetwork(ctx, db.UpdateServerPropertiesByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
		Properties:  properties,
	})
}

// PatchServer applies a partial server update within this network.
func (s NetworkQueries) PatchServer(ctx context.Context, arg db.PatchServerByNetworkParams) (db.Server, error) {
	server, err := s.PatchServerWithoutCacheInvalidation(ctx, arg)
	if err != nil {
		return db.Server{}, err
	}
	s.InvalidateServerStatusSnapshot(ctx, arg.ID)
	return server, nil
}

// PatchServerWithoutCacheInvalidation applies a partial server update without
// mutating the external status-snapshot cache.
func (s NetworkQueries) PatchServerWithoutCacheInvalidation(
	ctx context.Context,
	arg db.PatchServerByNetworkParams,
) (db.Server, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).PatchServerByNetwork(ctx, arg)
}

// InvalidateServerStatusSnapshot removes a server's cached status snapshot.
func (s NetworkQueries) InvalidateServerStatusSnapshot(ctx context.Context, id pgtype.UUID) {
	s.invalidateServerStatusSnapshot(ctx, id)
}

// DeleteServer deletes a server within this network.
func (s NetworkQueries) DeleteServer(ctx context.Context, id pgtype.UUID) error {
	if err := s.DeleteServerWithoutCacheInvalidation(ctx, id); err != nil {
		return err
	}
	s.invalidateServerStatusSnapshot(ctx, id)
	return nil
}

// DeleteServerUnchangedSince deletes a server within this network only while
// it still has the state and update time it had when it was read, and reports
// whether it did.
func (s NetworkQueries) DeleteServerUnchangedSince(
	ctx context.Context,
	id pgtype.UUID,
	state string,
	updatedAt pgtype.Timestamptz,
) (bool, error) {
	rowsAffected, err := db.New(s.executor).DeleteServerUnchangedSinceByNetwork(ctx, db.DeleteServerUnchangedSinceByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
		State:       state,
		UpdatedAt:   updatedAt,
	})
	if err != nil {
		return false, err
	}
	s.invalidateServerStatusSnapshot(ctx, id)
	return rowsAffected > 0, nil
}

// DeleteServerWithoutCacheInvalidation deletes a server within this network
// without touching the status cache. Callers in a transaction invalidate the
// snapshot after commit, so no cache I/O runs while the transaction holds the
// row lock.
func (s NetworkQueries) DeleteServerWithoutCacheInvalidation(ctx context.Context, id pgtype.UUID) error {
	return db.New(s.executor).DeleteServerByNetwork(ctx, db.DeleteServerByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// ServerStatusSnapshotCacheKey returns the cache key for a network-scoped server snapshot.
func ServerStatusSnapshotCacheKey(networkID pgtype.UUID, id pgtype.UUID) string {
	return fmt.Sprintf("server_status_snapshot:%s:%s", networkID.String(), id.String())
}

// InvalidateServerStatusSnapshot removes a server's cached status snapshot when caching is enabled.
func InvalidateServerStatusSnapshot(ctx context.Context, store cache.Store, networkID pgtype.UUID, id pgtype.UUID) {
	if store == nil {
		return
	}
	_ = store.Delete(ctx, ServerStatusSnapshotCacheKey(networkID, id))
}

func (s NetworkQueries) serverStatusSnapshotCacheKey(id pgtype.UUID) string {
	return ServerStatusSnapshotCacheKey(s.networkID, id)
}

func (s NetworkQueries) invalidateServerStatusSnapshot(ctx context.Context, id pgtype.UUID) {
	InvalidateServerStatusSnapshot(ctx, s.serverStatusSnapshotCache, s.networkID, id)
}

// GetServersForServerGroup returns the servers assigned to a group in this
// network, by ascending numerical ID.
func (s NetworkQueries) GetServersForServerGroup(ctx context.Context, serverGroupID pgtype.UUID) ([]db.Server, error) {
	return db.New(s.executor).GetServersForServerGroupByNetwork(ctx, db.GetServersForServerGroupByNetworkParams{
		McNetworkID:   s.networkID,
		ServerGroupID: serverGroupID,
	})
}

// GetServerGroup returns a server group by ID within this network.
func (s NetworkQueries) GetServerGroup(ctx context.Context, id pgtype.UUID) (db.ServerGroup, error) {
	return db.New(s.executor).GetServerGroupByIDAndNetwork(ctx, db.GetServerGroupByIDAndNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetServerGroupForUpdate locks the group until the current transaction ends.
func (s NetworkQueries) GetServerGroupForUpdate(ctx context.Context, id pgtype.UUID) (db.ServerGroup, error) {
	return db.New(s.executor).GetServerGroupByIDAndNetworkForUpdate(ctx, db.GetServerGroupByIDAndNetworkForUpdateParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetServerGroupByName returns a server group by name within this network.
func (s NetworkQueries) GetServerGroupByName(ctx context.Context, name string) (db.ServerGroup, error) {
	return db.New(s.executor).GetServerGroupByNetworkAndName(ctx, db.GetServerGroupByNetworkAndNameParams{
		McNetworkID: s.networkID,
		Name:        name,
	})
}

// CreateServerGroup creates a server group in this network.
func (s NetworkQueries) CreateServerGroup(ctx context.Context, arg db.CreateServerGroupParams) (db.ServerGroup, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).CreateServerGroup(ctx, arg)
}

// ListServerGroups returns all server groups in this network.
func (s NetworkQueries) ListServerGroups(ctx context.Context) ([]db.ServerGroup, error) {
	return db.New(s.executor).ListServerGroupsByNetwork(ctx, s.networkID)
}

// ListServerGroupsByActive returns server groups in this network with the requested active state.
func (s NetworkQueries) ListServerGroupsByActive(ctx context.Context, active bool) ([]db.ServerGroup, error) {
	return db.New(s.executor).ListServerGroupsByNetworkAndActive(ctx, db.ListServerGroupsByNetworkAndActiveParams{
		McNetworkID: s.networkID,
		Active:      active,
	})
}

// ListServerGroupsFiltered returns server groups constrained by optional activity and allowed IDs.
func (s NetworkQueries) ListServerGroupsFiltered(ctx context.Context, active *bool, allowedIDs []pgtype.UUID) ([]db.ServerGroup, error) {
	if len(allowedIDs) == 0 {
		if active != nil {
			return s.ListServerGroupsByActive(ctx, *active)
		}
		return s.ListServerGroups(ctx)
	}
	if active != nil {
		return db.New(s.executor).ListServerGroupsByNetworkAndActiveFilteredIDs(ctx, db.ListServerGroupsByNetworkAndActiveFilteredIDsParams{
			McNetworkID: s.networkID,
			Active:      *active,
			Column3:     allowedIDs,
		})
	}
	return db.New(s.executor).ListServerGroupsByNetworkFilteredIDs(ctx, db.ListServerGroupsByNetworkFilteredIDsParams{
		McNetworkID: s.networkID,
		Column2:     allowedIDs,
	})
}

// ListServerGroupsWithFilters returns server groups matching the supplied network-scoped filters.
func (s NetworkQueries) ListServerGroupsWithFilters(ctx context.Context, arg db.ListServerGroupsWithFiltersParams) ([]db.ServerGroup, error) {
	arg.NetworkID = s.networkID
	return db.New(s.executor).ListServerGroupsWithFilters(ctx, arg)
}

// GetServerGroupStats returns aggregate statistics for the requested server groups.
func (s NetworkQueries) GetServerGroupStats(ctx context.Context, serverGroupIDs []pgtype.UUID) ([]db.GetServerGroupStatsByNetworkRow, error) {
	return db.New(s.executor).GetServerGroupStatsByNetwork(ctx, db.GetServerGroupStatsByNetworkParams{
		Column1:     serverGroupIDs,
		McNetworkID: s.networkID,
	})
}

// GetRunningServersByGroups returns running-server data for the requested groups.
func (s NetworkQueries) GetRunningServersByGroups(ctx context.Context, serverGroupIDs []pgtype.UUID) ([]db.GetRunningServersByGroupsByNetworkRow, error) {
	return db.New(s.executor).GetRunningServersByGroupsByNetwork(ctx, db.GetRunningServersByGroupsByNetworkParams{
		Column1:     serverGroupIDs,
		McNetworkID: s.networkID,
	})
}

// UpdateServerGroup replaces mutable fields on a server group in this network.
func (s NetworkQueries) UpdateServerGroup(ctx context.Context, arg db.UpdateServerGroupByNetworkParams) (db.ServerGroup, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).UpdateServerGroupByNetwork(ctx, arg)
}

// UpdateServerGroupProperties updates only properties within this network.
func (s NetworkQueries) UpdateServerGroupProperties(ctx context.Context, id pgtype.UUID, properties []byte) (db.ServerGroup, error) {
	return db.New(s.executor).UpdateServerGroupPropertiesByNetwork(ctx, db.UpdateServerGroupPropertiesByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
		Properties:  properties,
	})
}

// PatchServerGroup applies a partial server-group update within this network.
func (s NetworkQueries) PatchServerGroup(ctx context.Context, arg db.PatchServerGroupByNetworkParams) (db.ServerGroup, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).PatchServerGroupByNetwork(ctx, arg)
}

// DeleteServerGroup deletes a server group within this network.
func (s NetworkQueries) DeleteServerGroup(ctx context.Context, id pgtype.UUID) error {
	return db.New(s.executor).DeleteServerGroupByNetwork(ctx, db.DeleteServerGroupByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetServerGroupTotalUsage returns the total usage attributed to a server group.
func (s NetworkQueries) GetServerGroupTotalUsage(ctx context.Context, serverGroupID pgtype.UUID) (int64, error) {
	return db.New(s.executor).GetServerGroupTotalUsageByNetwork(ctx, db.GetServerGroupTotalUsageByNetworkParams{
		ServerGroupID: serverGroupID,
		McNetworkID:   s.networkID,
	})
}

// CreateManualServerStart records a manual server-start request in this network.
func (s NetworkQueries) CreateManualServerStart(ctx context.Context, arg db.CreateManualServerStartParams) (db.ManualServerStart, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).CreateManualServerStart(ctx, arg)
}

// GetManualServerStarts returns the manual server-start requests for this network.
func (s NetworkQueries) GetManualServerStarts(ctx context.Context) ([]db.ManualServerStart, error) {
	return db.New(s.executor).GetManualServerStartsForNetworks(ctx, []pgtype.UUID{s.networkID})
}

// DeleteManualServerStartsForGroup deletes manual start requests for a server group.
func (s NetworkQueries) DeleteManualServerStartsForGroup(ctx context.Context, serverGroupID pgtype.UUID) error {
	return db.New(s.executor).DeleteManualServerStartsForGroupByNetwork(ctx, db.DeleteManualServerStartsForGroupByNetworkParams{
		McNetworkID:   s.networkID,
		ServerGroupID: serverGroupID,
	})
}

// GetPersistentServer returns a persistent server by ID within this network.
func (s NetworkQueries) GetPersistentServer(ctx context.Context, id pgtype.UUID) (db.PersistentServer, error) {
	return db.New(s.executor).GetPersistentServerByUniqueIdAndNetwork(ctx, db.GetPersistentServerByUniqueIdAndNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetPersistentServerForUpdate returns and locks a persistent server in this network.
func (s NetworkQueries) GetPersistentServerForUpdate(ctx context.Context, id pgtype.UUID) (db.PersistentServer, error) {
	return db.New(s.executor).GetPersistentServerByUniqueIdAndNetworkForUpdate(
		ctx,
		db.GetPersistentServerByUniqueIdAndNetworkForUpdateParams{
			ID:          id,
			McNetworkID: s.networkID,
		},
	)
}

// GetServerByGroupAndNumericalID returns the group's server with numericalID
// in this network. Numerical IDs are unique within a group.
func (s NetworkQueries) GetServerByGroupAndNumericalID(
	ctx context.Context,
	serverGroupID pgtype.UUID,
	numericalID int32,
) (db.Server, error) {
	return db.New(s.executor).GetServerByGroupAndNumericalIDByNetwork(ctx, db.GetServerByGroupAndNumericalIDByNetworkParams{
		McNetworkID:   s.networkID,
		ServerGroupID: serverGroupID,
		NumericalID:   numericalID,
	})
}

// GetServerForPersistentServer returns the server of a persistent server in
// this network. A persistent server has at most one.
func (s NetworkQueries) GetServerForPersistentServer(ctx context.Context, persistentServerID pgtype.UUID) (db.Server, error) {
	return db.New(s.executor).GetServerForPersistentServerByNetwork(ctx, db.GetServerForPersistentServerByNetworkParams{
		McNetworkID:        s.networkID,
		PersistentServerID: persistentServerID,
	})
}

// GetPersistentServerByName returns the named persistent server in this network.
func (s NetworkQueries) GetPersistentServerByName(ctx context.Context, name string) (db.PersistentServer, error) {
	return db.New(s.executor).GetPersistentServerByName(ctx, db.GetPersistentServerByNameParams{
		McNetworkID: s.networkID,
		Name:        name,
	})
}

// CreatePersistentServer creates a persistent server in this network.
func (s NetworkQueries) CreatePersistentServer(ctx context.Context, arg db.CreatePersistentServerParams) (db.PersistentServer, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).CreatePersistentServer(ctx, arg)
}

// ListPersistentServers returns all persistent servers in this network.
func (s NetworkQueries) ListPersistentServers(ctx context.Context) ([]db.PersistentServer, error) {
	return db.New(s.executor).ListPersistentServersByNetwork(ctx, s.networkID)
}

// ListPersistentServersFiltered returns persistent servers constrained to the allowed IDs.
func (s NetworkQueries) ListPersistentServersFiltered(ctx context.Context, allowedIDs []pgtype.UUID) ([]db.PersistentServer, error) {
	if len(allowedIDs) == 0 {
		return s.ListPersistentServers(ctx)
	}
	return db.New(s.executor).ListPersistentServersByNetworkFilteredIDs(ctx, db.ListPersistentServersByNetworkFilteredIDsParams{
		McNetworkID: s.networkID,
		Column2:     allowedIDs,
	})
}

// ListPersistentServersWithFilters returns persistent servers matching the supplied network-scoped filters.
func (s NetworkQueries) ListPersistentServersWithFilters(ctx context.Context, arg db.ListPersistentServersWithFiltersParams) ([]db.PersistentServer, error) {
	arg.NetworkID = s.networkID
	return db.New(s.executor).ListPersistentServersWithFilters(ctx, arg)
}

// UpdatePersistentServer replaces mutable fields on a persistent server in this network.
func (s NetworkQueries) UpdatePersistentServer(ctx context.Context, arg db.UpdatePersistentServerByNetworkParams) (db.PersistentServer, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).UpdatePersistentServerByNetwork(ctx, arg)
}

// PatchPersistentServer applies a partial persistent-server update within this network.
func (s NetworkQueries) PatchPersistentServer(ctx context.Context, arg db.PatchPersistentServerByNetworkParams) (db.PersistentServer, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).PatchPersistentServerByNetwork(ctx, arg)
}

// UpdatePersistentServerProperties replaces a persistent server's serialized properties and reports the affected row count.
func (s NetworkQueries) UpdatePersistentServerProperties(ctx context.Context, id pgtype.UUID, properties []byte) (int64, error) {
	return db.New(s.executor).UpdatePersistentServerPropertiesByNetwork(ctx, db.UpdatePersistentServerPropertiesByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
		Properties:  properties,
	})
}

// DeletePersistentServer deletes a persistent server within this network and reports the affected row count.
func (s NetworkQueries) DeletePersistentServer(ctx context.Context, id pgtype.UUID) (int64, error) {
	return db.New(s.executor).DeletePersistentServerByNetwork(ctx, db.DeletePersistentServerByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetBlueprint returns a blueprint by ID within this network.
func (s NetworkQueries) GetBlueprint(ctx context.Context, id pgtype.UUID) (db.Blueprint, error) {
	return db.New(s.executor).GetBlueprintByIDAndNetwork(ctx, db.GetBlueprintByIDAndNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetBlueprintForUpdate returns a blueprint in this network and locks it until the current transaction ends.
func (s NetworkQueries) GetBlueprintForUpdate(ctx context.Context, id pgtype.UUID) (db.Blueprint, error) {
	return db.New(s.executor).GetBlueprintByIDAndNetworkForUpdate(ctx, db.GetBlueprintByIDAndNetworkForUpdateParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// CreateBlueprint creates a blueprint in this network.
func (s NetworkQueries) CreateBlueprint(ctx context.Context, arg db.CreateBlueprintParams) (db.Blueprint, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).CreateBlueprint(ctx, arg)
}

// ListBlueprints returns all blueprints in this network.
func (s NetworkQueries) ListBlueprints(ctx context.Context) ([]db.Blueprint, error) {
	return db.New(s.executor).ListBlueprintsByNetwork(ctx, s.networkID)
}

// UpdateBlueprint replaces mutable fields on a blueprint in this network.
func (s NetworkQueries) UpdateBlueprint(ctx context.Context, arg db.UpdateBlueprintByNetworkParams) (db.Blueprint, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).UpdateBlueprintByNetwork(ctx, arg)
}

// PatchBlueprint applies a partial blueprint update within this network.
func (s NetworkQueries) PatchBlueprint(ctx context.Context, arg db.PatchBlueprintByNetworkParams) (db.Blueprint, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).PatchBlueprintByNetwork(ctx, arg)
}

// DeleteBlueprint deletes a blueprint within this network.
func (s NetworkQueries) DeleteBlueprint(ctx context.Context, id pgtype.UUID) error {
	return db.New(s.executor).DeleteBlueprintByNetwork(ctx, db.DeleteBlueprintByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetBlueprintTotalUsage returns the total usage attributed to a blueprint.
func (s NetworkQueries) GetBlueprintTotalUsage(ctx context.Context, blueprintID pgtype.UUID) (int32, error) {
	return db.New(s.executor).GetBlueprintTotalUsageByNetwork(ctx, db.GetBlueprintTotalUsageByNetworkParams{
		BlueprintID: blueprintID,
		McNetworkID: s.networkID,
	})
}

// GetPlugin returns a plugin by ID within this network.
func (s NetworkQueries) GetPlugin(ctx context.Context, id pgtype.UUID) (db.Plugin, error) {
	return db.New(s.executor).GetPluginByIDAndNetwork(ctx, db.GetPluginByIDAndNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetPluginForUpdate returns a plugin in this network and locks it until the current transaction ends.
func (s NetworkQueries) GetPluginForUpdate(ctx context.Context, id pgtype.UUID) (db.Plugin, error) {
	return db.New(s.executor).GetPluginByIDAndNetworkForUpdate(ctx, db.GetPluginByIDAndNetworkForUpdateParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// CreatePlugin creates a plugin in this network.
func (s NetworkQueries) CreatePlugin(ctx context.Context, arg db.CreatePluginParams) (db.Plugin, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).CreatePlugin(ctx, arg)
}

// GetPluginByDetails returns the plugin matching its name and source details.
func (s NetworkQueries) GetPluginByDetails(ctx context.Context, name string, sourceType string, sourceValue string) (db.Plugin, error) {
	return db.New(s.executor).GetPluginByDetails(ctx, db.GetPluginByDetailsParams{
		McNetworkID: s.networkID,
		Name:        name,
		SourceType:  sourceType,
		SourceValue: sourceValue,
	})
}

// ListPlugins returns all plugins in this network.
func (s NetworkQueries) ListPlugins(ctx context.Context) ([]db.Plugin, error) {
	return db.New(s.executor).ListPluginsForNetwork(ctx, s.networkID)
}

// UpdatePlugin replaces mutable fields on a plugin in this network.
func (s NetworkQueries) UpdatePlugin(ctx context.Context, arg db.UpdatePluginByNetworkParams) (db.Plugin, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).UpdatePluginByNetwork(ctx, arg)
}

// DeletePlugin deletes a plugin within this network.
func (s NetworkQueries) DeletePlugin(ctx context.Context, id pgtype.UUID) error {
	return db.New(s.executor).DeletePluginByNetwork(ctx, db.DeletePluginByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetPluginAssignment returns a plugin assignment by ID within this network.
func (s NetworkQueries) GetPluginAssignment(ctx context.Context, id pgtype.UUID) (db.PluginAssignment, error) {
	return db.New(s.executor).GetPluginAssignmentByIDAndNetwork(ctx, db.GetPluginAssignmentByIDAndNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetPluginAssignmentForUpdate returns a plugin assignment in this network and locks it until the current transaction ends.
func (s NetworkQueries) GetPluginAssignmentForUpdate(ctx context.Context, id pgtype.UUID) (db.PluginAssignment, error) {
	return db.New(s.executor).GetPluginAssignmentByIDAndNetworkForUpdate(ctx, db.GetPluginAssignmentByIDAndNetworkForUpdateParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// UpdatePluginAssignment replaces mutable fields on a plugin assignment in this network.
func (s NetworkQueries) UpdatePluginAssignment(ctx context.Context, arg db.UpdatePluginAssignmentByNetworkParams) (db.PluginAssignment, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).UpdatePluginAssignmentByNetwork(ctx, arg)
}

// AcquirePluginTargetLock takes the transaction-scoped advisory lock for a plugin target.
func (s NetworkQueries) AcquirePluginTargetLock(ctx context.Context, targetType string, targetID pgtype.UUID) error {
	return db.New(s.executor).AcquirePluginTargetAdvisoryLock(ctx, db.AcquirePluginTargetAdvisoryLockParams{
		NetworkID:  s.networkID,
		TargetType: targetType,
		TargetID:   targetID,
	})
}

// CreatePluginAssignment creates a plugin assignment in this network.
func (s NetworkQueries) CreatePluginAssignment(ctx context.Context, arg db.CreatePluginAssignmentParams) (db.PluginAssignment, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).CreatePluginAssignment(ctx, arg)
}

// CreatePluginAssignmentIfNotExists inserts a plugin assignment unless it
// already exists. It returns the inserted row, or none if it existed.
func (s NetworkQueries) CreatePluginAssignmentIfNotExists(ctx context.Context, arg db.CreatePluginAssignmentIfNotExistsParams) ([]db.PluginAssignment, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).CreatePluginAssignmentIfNotExists(ctx, arg)
}

// BulkDeletePluginAssignments deletes the requested plugin assignments within
// this network and returns the deleted rows.
func (s NetworkQueries) BulkDeletePluginAssignments(ctx context.Context, ids []pgtype.UUID) ([]db.PluginAssignment, error) {
	return db.New(s.executor).BulkDeletePluginAssignmentsByNetwork(ctx, db.BulkDeletePluginAssignmentsByNetworkParams{
		Column1:     ids,
		McNetworkID: s.networkID,
	})
}

// ListPluginAssignmentsWithDetails returns all plugin assignments and plugin details in this network.
func (s NetworkQueries) ListPluginAssignmentsWithDetails(ctx context.Context) ([]db.ListPluginAssignmentsWithDetailsForNetworkRow, error) {
	return db.New(s.executor).ListPluginAssignmentsWithDetailsForNetwork(ctx, s.networkID)
}

// DeletePluginAssignment deletes a plugin assignment within this network.
func (s NetworkQueries) DeletePluginAssignment(ctx context.Context, id pgtype.UUID) error {
	return db.New(s.executor).DeletePluginAssignmentByNetwork(ctx, db.DeletePluginAssignmentByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetPluginAssignmentsForServerGroup returns detailed plugin assignments for a server group.
func (s NetworkQueries) GetPluginAssignmentsForServerGroup(ctx context.Context, serverGroupID pgtype.UUID) ([]db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkRow, error) {
	return db.New(s.executor).GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork(ctx, db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkParams{
		ServerGroupID: serverGroupID,
		McNetworkID:   s.networkID,
	})
}

// GetPluginAssignmentsForPersistentServer returns detailed plugin assignments for a persistent server.
func (s NetworkQueries) GetPluginAssignmentsForPersistentServer(ctx context.Context, persistentServerID pgtype.UUID) ([]db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkRow, error) {
	return db.New(s.executor).GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetwork(ctx, db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkParams{
		PersistentServerID: persistentServerID,
		McNetworkID:        s.networkID,
	})
}

// GetPluginCollection returns a plugin collection by ID within this network.
func (s NetworkQueries) GetPluginCollection(ctx context.Context, id pgtype.UUID) (db.PluginCollection, error) {
	return db.New(s.executor).GetPluginCollectionByIDAndNetwork(ctx, db.GetPluginCollectionByIDAndNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetPluginCollectionForUpdate returns a plugin collection in this network and locks it until the current transaction ends.
func (s NetworkQueries) GetPluginCollectionForUpdate(ctx context.Context, id pgtype.UUID) (db.PluginCollection, error) {
	return db.New(s.executor).GetPluginCollectionByIDAndNetworkForUpdate(ctx, db.GetPluginCollectionByIDAndNetworkForUpdateParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// CreatePluginCollection creates a plugin collection in this network.
func (s NetworkQueries) CreatePluginCollection(ctx context.Context, arg db.CreatePluginCollectionParams) (db.PluginCollection, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).CreatePluginCollection(ctx, arg)
}

// ListPluginCollections returns all plugin collections in this network.
func (s NetworkQueries) ListPluginCollections(ctx context.Context) ([]db.PluginCollection, error) {
	return db.New(s.executor).ListPluginCollectionsForNetwork(ctx, s.networkID)
}

// UpdatePluginCollection replaces mutable fields on a plugin collection in this network.
func (s NetworkQueries) UpdatePluginCollection(ctx context.Context, arg db.UpdatePluginCollectionByNetworkParams) (db.PluginCollection, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).UpdatePluginCollectionByNetwork(ctx, arg)
}

// DeletePluginCollection deletes a plugin collection within this network.
func (s NetworkQueries) DeletePluginCollection(ctx context.Context, id pgtype.UUID) error {
	return db.New(s.executor).DeletePluginCollectionByNetwork(ctx, db.DeletePluginCollectionByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetPluginCollectionPlugin returns a plugin-collection membership by ID.
func (s NetworkQueries) GetPluginCollectionPlugin(ctx context.Context, id pgtype.UUID) (db.PluginCollectionPlugin, error) {
	return db.New(s.executor).GetPluginCollectionPluginByIDAndNetwork(ctx, db.GetPluginCollectionPluginByIDAndNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetPluginCollectionPluginForUpdate returns a plugin-collection membership in this network and locks it until the current transaction ends.
func (s NetworkQueries) GetPluginCollectionPluginForUpdate(ctx context.Context, id pgtype.UUID) (db.PluginCollectionPlugin, error) {
	return db.New(s.executor).GetPluginCollectionPluginByIDAndNetworkForUpdate(ctx, db.GetPluginCollectionPluginByIDAndNetworkForUpdateParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// CreatePluginCollectionPlugin adds a plugin to a collection in this network.
func (s NetworkQueries) CreatePluginCollectionPlugin(ctx context.Context, arg db.CreatePluginCollectionPluginParams) (db.PluginCollectionPlugin, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).CreatePluginCollectionPlugin(ctx, arg)
}

// DeletePluginCollectionPlugin removes a plugin-collection membership in this network.
func (s NetworkQueries) DeletePluginCollectionPlugin(ctx context.Context, id pgtype.UUID) error {
	return db.New(s.executor).DeletePluginCollectionPluginByNetwork(ctx, db.DeletePluginCollectionPluginByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// ListPluginCollectionPlugins returns detailed plugin memberships for a collection.
func (s NetworkQueries) ListPluginCollectionPlugins(ctx context.Context, pluginCollectionID pgtype.UUID) ([]db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkRow, error) {
	return db.New(s.executor).ListPluginCollectionPluginsWithDetailsForCollectionByNetwork(ctx, db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkParams{
		PluginCollectionID: pluginCollectionID,
		McNetworkID:        s.networkID,
	})
}

// GetPluginCollectionAssignment returns a collection assignment by ID within this network.
func (s NetworkQueries) GetPluginCollectionAssignment(ctx context.Context, id pgtype.UUID) (db.PluginCollectionAssignment, error) {
	return db.New(s.executor).GetPluginCollectionAssignmentByIDAndNetwork(ctx, db.GetPluginCollectionAssignmentByIDAndNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetPluginCollectionAssignmentForUpdate returns a collection assignment in this network and locks it until the current transaction ends.
func (s NetworkQueries) GetPluginCollectionAssignmentForUpdate(ctx context.Context, id pgtype.UUID) (db.PluginCollectionAssignment, error) {
	return db.New(s.executor).GetPluginCollectionAssignmentByIDAndNetworkForUpdate(ctx, db.GetPluginCollectionAssignmentByIDAndNetworkForUpdateParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// CreatePluginCollectionAssignment creates a collection assignment in this network.
func (s NetworkQueries) CreatePluginCollectionAssignment(ctx context.Context, arg db.CreatePluginCollectionAssignmentParams) (db.PluginCollectionAssignment, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).CreatePluginCollectionAssignment(ctx, arg)
}

// CreatePluginCollectionAssignmentIfNotExists inserts a collection assignment
// unless it already exists. It returns the inserted row, or none if it existed.
func (s NetworkQueries) CreatePluginCollectionAssignmentIfNotExists(ctx context.Context, arg db.CreatePluginCollectionAssignmentIfNotExistsParams) ([]db.PluginCollectionAssignment, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).CreatePluginCollectionAssignmentIfNotExists(ctx, arg)
}

// DeletePluginCollectionAssignment deletes a collection assignment within this network.
func (s NetworkQueries) DeletePluginCollectionAssignment(ctx context.Context, id pgtype.UUID) error {
	return db.New(s.executor).DeletePluginCollectionAssignmentByNetwork(ctx, db.DeletePluginCollectionAssignmentByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// ListPluginCollectionAssignments returns all detailed collection assignments in this network.
func (s NetworkQueries) ListPluginCollectionAssignments(ctx context.Context) ([]db.ListPluginCollectionAssignmentsWithDetailsForNetworkRow, error) {
	return db.New(s.executor).ListPluginCollectionAssignmentsWithDetailsForNetwork(ctx, s.networkID)
}

// GetPluginCollectionAssignmentsForServerGroup returns collection assignments for a server group.
func (s NetworkQueries) GetPluginCollectionAssignmentsForServerGroup(ctx context.Context, serverGroupID pgtype.UUID) ([]db.GetPluginCollectionAssignmentsForServerGroupByNetworkRow, error) {
	return db.New(s.executor).GetPluginCollectionAssignmentsForServerGroupByNetwork(ctx, db.GetPluginCollectionAssignmentsForServerGroupByNetworkParams{
		ServerGroupID: serverGroupID,
		McNetworkID:   s.networkID,
	})
}

// GetPluginCollectionAssignmentsForPersistentServer returns collection assignments for a persistent server.
func (s NetworkQueries) GetPluginCollectionAssignmentsForPersistentServer(ctx context.Context, persistentServerID pgtype.UUID) ([]db.GetPluginCollectionAssignmentsForPersistentServerByNetworkRow, error) {
	return db.New(s.executor).GetPluginCollectionAssignmentsForPersistentServerByNetwork(ctx, db.GetPluginCollectionAssignmentsForPersistentServerByNetworkParams{
		PersistentServerID: persistentServerID,
		McNetworkID:        s.networkID,
	})
}

// GetServerhost returns a server host by ID within this network.
func (s NetworkQueries) GetServerhost(ctx context.Context, id pgtype.UUID) (db.Serverhost, error) {
	return db.New(s.executor).GetServerhostByIDAndNetwork(ctx, db.GetServerhostByIDAndNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetServerhostForUpdate returns and locks a server host in this network
// until the current transaction ends.
func (s NetworkQueries) GetServerhostForUpdate(ctx context.Context, id pgtype.UUID) (db.Serverhost, error) {
	return db.New(s.executor).GetServerhostByIDAndNetworkForUpdate(ctx, db.GetServerhostByIDAndNetworkForUpdateParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetServerhostByGatewaySlug returns a server host by its gateway slug.
func (s NetworkQueries) GetServerhostByGatewaySlug(ctx context.Context, slug string) (db.Serverhost, error) {
	return db.New(s.executor).GetServerhostByGatewaySlug(ctx, db.GetServerhostByGatewaySlugParams{
		McNetworkID:           s.networkID,
		ServerhostGatewaySlug: slug,
	})
}

// RegisterServerhost registers a server host in this network.
func (s NetworkQueries) RegisterServerhost(ctx context.Context, arg db.RegisterServerhostParams) (db.Serverhost, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).RegisterServerhost(ctx, arg)
}

// ListServerhosts returns all server hosts in this network.
func (s NetworkQueries) ListServerhosts(ctx context.Context) ([]db.Serverhost, error) {
	return db.New(s.executor).GetServerHostsForNetwork(ctx, s.networkID)
}

// ListActiveServerhosts returns active server hosts in this network.
func (s NetworkQueries) ListActiveServerhosts(ctx context.Context) ([]db.Serverhost, error) {
	return db.New(s.executor).GetActiveServerhostsForNetwork(ctx, s.networkID)
}

// UpdateServerhost replaces mutable fields on a server host in this network.
func (s NetworkQueries) UpdateServerhost(ctx context.Context, arg db.UpdateServerhostByNetworkParams) (db.Serverhost, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).UpdateServerhostByNetwork(ctx, arg)
}

// DeactivateServerhost marks a server host inactive within this network.
func (s NetworkQueries) DeactivateServerhost(ctx context.Context, id pgtype.UUID) (db.Serverhost, error) {
	return db.New(s.executor).DeactivateServerhostByNetwork(ctx, db.DeactivateServerhostByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// ReactivateServerhost marks a server host active within this network.
func (s NetworkQueries) ReactivateServerhost(ctx context.Context, id pgtype.UUID) (db.Serverhost, error) {
	return db.New(s.executor).ReactivateServerhostByNetwork(ctx, db.ReactivateServerhostByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// ServerhostResourceSpecs contains machine resource metadata reported by a server host.
// Reported distinguishes older clients that do not send resource specs from a
// newer client reporting unavailable optional values.
type ServerhostResourceSpecs struct {
	Reported                bool
	TotalMemoryBytes        pgtype.Int8
	TotalDiskSpaceBytes     pgtype.Int8
	AvailableDiskSpaceBytes pgtype.Int8
	OperatingSystem         pgtype.Text
	OperatingSystemVersion  pgtype.Text
	Architecture            pgtype.Text
}

// UpdateServerhostKeepAlive records current liveness and runtime metadata for a server host.
func (s NetworkQueries) UpdateServerhostKeepAlive(
	ctx context.Context,
	id pgtype.UUID,
	startedAt pgtype.Timestamptz,
	version string,
	installedJavaVersions []int32,
	resourceSpecs ServerhostResourceSpecs,
) (db.Serverhost, error) {
	return db.New(s.executor).UpdateServerhostKeepAliveByNetwork(ctx, db.UpdateServerhostKeepAliveByNetworkParams{
		ID:                      id,
		McNetworkID:             s.networkID,
		StartedAt:               startedAt,
		Version:                 version,
		InstalledJavaVersions:   installedJavaVersions,
		ResourceSpecsReported:   resourceSpecs.Reported,
		TotalMemoryBytes:        resourceSpecs.TotalMemoryBytes,
		TotalDiskSpaceBytes:     resourceSpecs.TotalDiskSpaceBytes,
		AvailableDiskSpaceBytes: resourceSpecs.AvailableDiskSpaceBytes,
		OperatingSystem:         resourceSpecs.OperatingSystem,
		OperatingSystemVersion:  resourceSpecs.OperatingSystemVersion,
		Architecture:            resourceSpecs.Architecture,
	})
}

// UpdateServerhostGatewayLastConnected records a server host's latest gateway connection.
func (s NetworkQueries) UpdateServerhostGatewayLastConnected(ctx context.Context, id pgtype.UUID) (db.Serverhost, error) {
	return db.New(s.executor).UpdateServerhostGatewayLastConnectedByNetwork(ctx, db.UpdateServerhostGatewayLastConnectedByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// DeleteServerhost deletes a server host within this network.
func (s NetworkQueries) DeleteServerhost(ctx context.Context, id pgtype.UUID) error {
	return db.New(s.executor).DeleteServerhostByNetwork(ctx, db.DeleteServerhostByNetworkParams{
		ID:          id,
		McNetworkID: s.networkID,
	})
}

// GetServerhostUsageCount returns the number of resources using a server host.
func (s NetworkQueries) GetServerhostUsageCount(ctx context.Context, serverhostID pgtype.UUID) (int64, error) {
	return db.New(s.executor).GetServerhostUsageCountByNetwork(ctx, db.GetServerhostUsageCountByNetworkParams{
		ServerhostID: serverhostID,
		McNetworkID:  s.networkID,
	})
}

// ListServersWithFilters returns servers matching the supplied network-scoped filters.
func (s NetworkQueries) ListServersWithFilters(ctx context.Context, arg db.ListServersWithFiltersParams) ([]db.ListServersWithFiltersRow, error) {
	arg.McNetworkID = s.networkID
	return db.New(s.executor).ListServersWithFilters(ctx, arg)
}

// ListActiveServersForPersistentServerPlayerCount returns active servers used to aggregate persistent-server player counts.
func (s NetworkQueries) ListActiveServersForPersistentServerPlayerCount(
	ctx context.Context,
	persistentServerIDs []pgtype.UUID,
	states []string,
) ([]db.ListActiveServersForPersistentServerPlayerCountRow, error) {
	return db.New(s.executor).ListActiveServersForPersistentServerPlayerCount(ctx, db.ListActiveServersForPersistentServerPlayerCountParams{
		NetworkID:           s.networkID,
		States:              states,
		PersistentServerIds: persistentServerIDs,
	})
}

// GetNetworkStats returns aggregate statistics for this network.
func (s NetworkQueries) GetNetworkStats(ctx context.Context) (db.GetNetworkStatsRow, error) {
	return db.New(s.executor).GetNetworkStats(ctx, s.networkID)
}

// GetActiveServerIDs returns the IDs of active servers in this network.
func (s NetworkQueries) GetActiveServerIDs(ctx context.Context) ([]pgtype.UUID, error) {
	return db.New(s.executor).GetActiveServerIDs(ctx, s.networkID)
}

// GetActiveNonProxyServerIDs returns the IDs of active non-proxy servers in this network.
func (s NetworkQueries) GetActiveNonProxyServerIDs(ctx context.Context) ([]pgtype.UUID, error) {
	return db.New(s.executor).GetActiveNonProxyServerIDs(ctx, s.networkID)
}
