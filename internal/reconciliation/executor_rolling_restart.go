package reconciliation

import (
	"context"
	"fmt"

	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
)

// completeRollingRestarts lets PostgreSQL check whether each observed operation
// has any old servers left. The operation ID protects a concurrent restart request.
func (r *Executor) completeRollingRestarts(ctx context.Context, info *util.NetworkInfo) (int, error) {
	completedCount := 0
	for _, restart := range info.GetRollingRestarts() {
		if restart.McNetworkID != info.GetNetwork().ID {
			continue
		}
		completed, err := r.database.RollingRestartCompleter.CompleteRollingRestart(ctx, db.CompleteRollingRestartParams{
			McNetworkID: restart.McNetworkID, ServerGroupID: restart.ServerGroupID, ID: restart.ID,
		})
		if err != nil {
			return completedCount, fmt.Errorf("complete rolling restart for group %s: %w", restart.ServerGroupID.String(), err)
		}
		completedCount += int(completed)
	}
	return completedCount, nil
}
