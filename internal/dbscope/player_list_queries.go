package dbscope

import (
	"context"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
)

// PlayerListQueries controls planning for the parameter-dependent player list.
type PlayerListQueries struct {
	executor executor
}

// NewPlayerListQueries uses the supplied pool or transaction for player lists.
func NewPlayerListQueries(executor executor) PlayerListQueries {
	return PlayerListQueries{executor: executor}
}

// ListNetworkPlayers plans each request using its sort and filter values.
func (q PlayerListQueries) ListNetworkPlayers(ctx context.Context, params db.ListNetworkPlayersParams) ([]db.ListNetworkPlayersRow, error) {
	return db.New(playerListPlanExecutor{q.executor}).ListNetworkPlayers(ctx, params)
}

// CountNetworkPlayers uses the same filters and the connection's normal query mode.
func (q PlayerListQueries) CountNetworkPlayers(ctx context.Context, params db.CountNetworkPlayersParams) (int64, error) {
	return db.New(q.executor).CountNetworkPlayers(ctx, params)
}

type playerListPlanExecutor struct {
	executor
}

func (e playerListPlanExecutor) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	// A cached statement can switch to a generic plan that cannot simplify
	// ORDER BY CASE and scans the whole profile roster before LIMIT. Exec
	// binds parameters through the extended protocol in one round trip but
	// reparses the unnamed statement each time, retaining custom planning in
	// PostgreSQL's default plan_cache_mode=auto. All arguments use pgx types.
	options := make([]any, 0, len(args)+1)
	options = append(options, pgx.QueryExecModeExec)
	options = append(options, args...)
	return e.executor.Query(ctx, sql, options...)
}
