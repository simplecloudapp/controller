package dbscope

import (
	"context"
	"time"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

// StopServerForRestart marks the server as stopping only if an open request still allows it.
func (s NetworkQueries) StopServerForRestart(
	ctx context.Context,
	serverID pgtype.UUID,
	now time.Time,
) (bool, error) {
	rows, err := db.New(s.executor).StopServerForRestartByNetwork(ctx, db.StopServerForRestartByNetworkParams{
		Now:         pgtype.Timestamptz{Time: now, Valid: true},
		ServerID:    serverID,
		McNetworkID: s.networkID,
	})
	if err != nil {
		return false, err
	}
	if rows > 0 {
		s.invalidateServerStatusSnapshot(ctx, serverID)
	}
	return rows > 0, nil
}
