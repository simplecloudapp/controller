package server

import (
	"context"
	"controller-v2/internal/allocation"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
)

// Registerer persists allocations while assigning unique numerical IDs within each group.
type Registerer struct {
	queries         serverRegistrationQueries
	usedIDsPerGroup map[pgtype.UUID]map[int32]bool
}

type serverRegistrationQueries interface {
	CreateServer(ctx context.Context, arg db.CreateServerParams) (db.Server, error)
}

// NewRegisterer creates a registerer initialized with allocated server IDs.
func NewRegisterer(queries serverRegistrationQueries, allServers []*db.Server) *Registerer {
	usedIDsPerGroup := make(map[pgtype.UUID]map[int32]bool)

	for _, server := range allServers {
		if server.ServerGroupID.Valid {
			if usedIDsPerGroup[server.ServerGroupID] == nil {
				usedIDsPerGroup[server.ServerGroupID] = make(map[int32]bool)
			}
			usedIDsPerGroup[server.ServerGroupID][server.NumericalID] = true
		}
	}

	return &Registerer{
		queries:         queries,
		usedIDsPerGroup: usedIDsPerGroup,
	}
}

// RegisterServer creates a server record for an allocation.
func (r *Registerer) RegisterServer(ctx context.Context, allocation allocation.ServerAllocation) (*db.Server, error) {
	if allocation.Candidate.IsPersistent {
		return r.registerPersistentServer(ctx, allocation)
	}
	return r.registerGroupServer(ctx, allocation)
}

// RegisterServers creates server records for a sequence of allocations. It registers them in
// order and stops at the first error, so the returned servers belong to the first allocations,
// one each, also when it returns an error.
func (r *Registerer) RegisterServers(ctx context.Context, allocations []allocation.ServerAllocation) ([]*db.Server, error) {
	servers := make([]*db.Server, 0, len(allocations))

	for _, allocation := range allocations {
		server, err := r.RegisterServer(ctx, allocation)
		if err != nil {
			return servers, fmt.Errorf("failed to register server for allocation %v: %w", allocation, err)
		}
		servers = append(servers, server)
	}

	return servers, nil
}

func (r *Registerer) registerGroupServer(ctx context.Context, serverAllocation allocation.ServerAllocation) (*db.Server, error) {
	serverGroup := serverAllocation.Candidate.Group
	if serverGroup == nil {
		return nil, fmt.Errorf("server group is nil for allocation %v", serverAllocation)
	}

	serverID := r.determineNextServerID(serverGroup)
	if r.usedIDsPerGroup[serverGroup.ID] == nil {
		r.usedIDsPerGroup[serverGroup.ID] = make(map[int32]bool)
	}
	r.usedIDsPerGroup[serverGroup.ID][serverID] = true

	server, err := r.queries.CreateServer(ctx, db.CreateServerParams{
		McNetworkID:        serverGroup.McNetworkID,
		ServerGroupID:      serverGroup.ID,
		PersistentServerID: pgtype.UUID{Valid: false},
		ServerhostID:       serverAllocation.Serverhost.ID,
		NumericalID:        serverID,
		MinMemory:          int64(serverGroup.MinMemory),
		MaxMemory:          int64(serverGroup.MaxMemory),
		MaxPlayers:         int64(serverGroup.MaxPlayers),
		Properties:         serverGroup.Properties,
		State:              util.ServerStateQueued,
	})

	if err != nil {
		return nil, fmt.Errorf("failed to register server for group: %w", err)
	}

	return &server, nil
}

func (r *Registerer) registerPersistentServer(ctx context.Context, serverAllocation allocation.ServerAllocation) (*db.Server, error) {
	persistentServer := serverAllocation.Candidate.PersistentServer
	if persistentServer == nil {
		return nil, fmt.Errorf("persistent server is nil for allocation %v", serverAllocation)
	}

	serverID := -1
	server, err := r.queries.CreateServer(ctx, db.CreateServerParams{
		McNetworkID:        persistentServer.McNetworkID,
		ServerGroupID:      pgtype.UUID{Valid: false},
		PersistentServerID: persistentServer.ID,
		ServerhostID:       serverAllocation.Serverhost.ID,
		NumericalID:        int32(serverID),
		MinMemory:          int64(persistentServer.MinMemory),
		MaxMemory:          int64(persistentServer.MaxMemory),
		MaxPlayers:         int64(persistentServer.MaxPlayers),
		Properties:         persistentServer.Properties,
		State:              util.ServerStateQueued,
	})

	if err != nil {
		return nil, fmt.Errorf("failed to register server for persistent server: %w", err)
	}

	return &server, nil
}

func (r *Registerer) determineNextServerID(group *db.ServerGroup) int32 {
	usedIDs := r.usedIDsPerGroup[group.ID]

	var nextID int32 = 1
	for {
		if usedIDs == nil || !usedIDs[nextID] {
			return nextID
		}
		nextID++
	}
}
