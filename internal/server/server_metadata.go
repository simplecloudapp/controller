package server

import (
	"context"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"

	"github.com/google/uuid"
)

// GetOrFetchServerMetadata checks the cache first, then fetches from DB if not found.
// If server is nil and cache misses, it will be fetched from the database.
func GetOrFetchServerMetadata(
	ctx context.Context,
	scope networkscope.NetworkScope,
	metadataStore cache.MetadataStore,
	serverID uuid.UUID,
	server *db.Server,
) *cache.ServerMetadata {
	if metadata, err := metadataStore.GetServerMetadata(ctx, serverID.String()); err == nil {
		return metadata
	}

	return fetchAndCacheMetadata(ctx, scope, metadataStore, serverID, server)
}

func fetchAndCacheMetadata(
	ctx context.Context,
	scope networkscope.NetworkScope,
	metadataStore cache.MetadataStore,
	serverID uuid.UUID,
	server *db.Server,
) *cache.ServerMetadata {
	queries := scope.Queries()
	if server == nil {
		fetched, err := queries.GetServer(ctx, uuidToPgtype(serverID))
		if err != nil {
			return nil
		}
		server = &fetched
	}
	if server.McNetworkID != queries.NetworkID() {
		return nil
	}

	metadata := &cache.ServerMetadata{
		ServerID:    serverID.String(),
		NumericalID: server.NumericalID,
	}

	populateNetworkInfo(ctx, queries, server, metadata)
	populateServerGroupInfo(ctx, queries, server, metadata)
	populatePersistentServerInfo(ctx, queries, server, metadata)
	populateServerhostInfo(ctx, queries, server, metadata)

	metadata.ServerName = util.FormatServerName(metadata.ServerGroupName, metadata.PersistentServerName, server.NumericalID)

	_ = metadataStore.SetServerMetadata(ctx, serverID.String(), *metadata)
	return metadata
}

func populateNetworkInfo(ctx context.Context, scope dbscope.NetworkQueries, server *db.Server, metadata *cache.ServerMetadata) {
	metadata.NetworkID = uuid.UUID(server.McNetworkID.Bytes).String()

	if network, err := scope.GetNetwork(ctx); err == nil {
		metadata.NetworkName = network.Name
	}
}

func populateServerGroupInfo(ctx context.Context, scope dbscope.NetworkQueries, server *db.Server, metadata *cache.ServerMetadata) {
	if !server.ServerGroupID.Valid {
		return
	}

	groupID := uuid.UUID(server.ServerGroupID.Bytes).String()
	metadata.ServerGroupID = &groupID

	group, err := scope.GetServerGroup(ctx, server.ServerGroupID)
	if err != nil {
		return
	}

	metadata.ServerGroupName = group.Name
	metadata.ServerType = group.Type
	metadata.Tags = group.Tags
}

func populatePersistentServerInfo(ctx context.Context, scope dbscope.NetworkQueries, server *db.Server, metadata *cache.ServerMetadata) {
	if !server.PersistentServerID.Valid {
		return
	}

	psID := uuid.UUID(server.PersistentServerID.Bytes).String()
	metadata.PersistentServerID = &psID

	ps, err := scope.GetPersistentServer(ctx, server.PersistentServerID)
	if err != nil {
		return
	}

	metadata.PersistentServerName = ps.Name
	metadata.ServerType = ps.Type
	metadata.Tags = ps.Tags
}

func populateServerhostInfo(ctx context.Context, scope dbscope.NetworkQueries, server *db.Server, metadata *cache.ServerMetadata) {
	if !server.ServerhostID.Valid {
		return
	}

	hostID := uuid.UUID(server.ServerhostID.Bytes).String()
	metadata.ServerhostID = &hostID

	if host, err := scope.GetServerhost(ctx, server.ServerhostID); err == nil {
		metadata.ServerhostName = host.HostName
	}
}
