package reconciliation

import (
	"context"
	"fmt"
	"time"

	"controller-v2/internal/network/util"
	planner "controller-v2/internal/reconciler"
)

func (r *Executor) deleteStuckServers(ctx context.Context, info *util.NetworkInfo) (int, error) {
	stuck := planner.SelectStuckServers(info.GetServersWithMetrics(), time.Now())
	if len(stuck) == 0 {
		return 0, nil
	}

	scope, err := r.scopeFactory.ForNetworkUUID(info.GetNetwork().ID)
	if err != nil {
		return 0, fmt.Errorf("network scope: %w", err)
	}
	return r.serverDeleter.DeleteStuckServers(ctx, scope, stuck)
}
