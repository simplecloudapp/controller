package dbscope

import (
	"context"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

// StartRollingRestart starts or replaces the rolling restart for a group in this network.
func (s NetworkQueries) StartRollingRestart(ctx context.Context, groupID pgtype.UUID) error {
	return db.New(s.executor).StartRollingRestart(ctx, db.StartRollingRestartParams{
		McNetworkID:   s.networkID,
		ServerGroupID: groupID,
	})
}

// GetRollingRestart returns the group's rolling restart within this network.
func (s NetworkQueries) GetRollingRestart(ctx context.Context, groupID pgtype.UUID) (db.RollingRestart, error) {
	return db.New(s.executor).GetRollingRestart(ctx, db.GetRollingRestartParams{
		McNetworkID:   s.networkID,
		ServerGroupID: groupID,
	})
}

// DeleteRollingRestart cancels the group's rolling restart within this network.
func (s NetworkQueries) DeleteRollingRestart(ctx context.Context, groupID pgtype.UUID) error {
	return db.New(s.executor).DeleteRollingRestart(ctx, db.DeleteRollingRestartParams{
		McNetworkID:   s.networkID,
		ServerGroupID: groupID,
	})
}
