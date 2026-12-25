// Package networkscope creates query sets restricted to a single network.
package networkscope

import (
	"context"
	"fmt"

	"controller-v2/internal/cache"
	"controller-v2/internal/dbscope"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type executor interface {
	Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error)
	Query(context.Context, string, ...interface{}) (pgx.Rows, error)
	QueryRow(context.Context, string, ...interface{}) pgx.Row
}

// NetworkScope provides queries restricted to one network.
type NetworkScope struct {
	networkID string
	queries   dbscope.NetworkQueries
}

// Factory creates network-scoped query sets.
type Factory struct {
	executor                  executor
	serverStatusSnapshotCache cache.Store
}

// NewFactory creates network scopes backed by executor.
func NewFactory(executor executor, serverStatusSnapshotCache cache.Store) Factory {
	return Factory{
		executor:                  executor,
		serverStatusSnapshotCache: serverStatusSnapshotCache,
	}
}

// ForNetwork creates a scope for a textual network ID.
func (f Factory) ForNetwork(networkID string) (NetworkScope, error) {
	return fromNetworkID(f.executor, networkID, f.serverStatusSnapshotCache)
}

// ForNetworkUUID creates a scope for a typed network UUID.
func (f Factory) ForNetworkUUID(networkUUID pgtype.UUID) (NetworkScope, error) {
	return fromNetworkUUID(f.executor, networkUUID, f.serverStatusSnapshotCache)
}

// NetworkID returns the textual ID of the scoped network.
func (s NetworkScope) NetworkID() string {
	return s.networkID
}

// Queries returns the queries restricted to the scoped network.
func (s NetworkScope) Queries() dbscope.NetworkQueries {
	return s.queries
}

func fromNetworkID(executor executor, networkID string, serverStatusSnapshotCache cache.Store) (NetworkScope, error) {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return NetworkScope{}, fmt.Errorf("invalid network ID %q: %w", networkID, err)
	}
	return fromNetworkUUID(executor, networkUUID, serverStatusSnapshotCache)
}

func fromNetworkUUID(executor executor, networkUUID pgtype.UUID, serverStatusSnapshotCache cache.Store) (NetworkScope, error) {
	if !networkUUID.Valid {
		return NetworkScope{}, fmt.Errorf("invalid network ID")
	}
	return NetworkScope{
		networkID: networkUUID.String(),
		queries:   dbscope.NewNetworkQueriesWithServerStatusSnapshotCache(executor, networkUUID, serverStatusSnapshotCache),
	}, nil
}
