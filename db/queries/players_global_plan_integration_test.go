//go:build integration

package queries_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// Keep the connection for the entire mixed-sort workload: prepared-plan history
// belongs to a connection, and short correctness fixtures do not expose this bug.
func TestPlayerListDefaultPageAfterMixedSortPlanning(t *testing.T) {
	ctx := t.Context()
	database, cleanup, err := integrationEnvironment.CloneDatabase(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	conn, err := database.Pool().Acquire(ctx)
	require.NoError(t, err)
	defer conn.Release()

	seedPlayerPlanFixture(t, conn.Conn())
	_, err = conn.Exec(ctx, "SET plan_cache_mode = auto")
	require.NoError(t, err)
	recorder := &playerPlanRecorder{Conn: conn.Conn()}
	queries := dbscope.NewPlayerListQueries(recorder)
	params := db.ListNetworkPlayersParams{
		NetworkID: playerFixtureUUID(1), PresenceMode: "any",
		SortBy: "name", SortOrder: "desc", PageLimit: 50,
	}
	for range 6 {
		rows, err := queries.ListNetworkPlayers(ctx, params)
		require.NoError(t, err)
		require.Len(t, rows, 50)
	}
	params.SortBy = "last_seen"
	for i := range 8 {
		rows, err := queries.ListNetworkPlayers(ctx, params)
		require.NoError(t, err)
		require.Len(t, rows, 50)
		for j, row := range rows {
			require.Equal(t, playerFixtureUUID(100000-j), row.PlayerID)
		}
		plan := explainPlayerPage(t, recorder)
		profileReads := plan.Plan.profileReads()
		t.Logf("last_seen request %d: %.3f ms, profile rows visited %.0f", i+1, plan.ExecutionTime, profileReads)
		require.Positive(t, profileReads, "the page must resolve player names")
		require.LessOrEqual(t, profileReads, float64(1000), "default page must not visit the full 100,000-player profile roster")
	}
}

type playerPlanRecorder struct {
	*pgx.Conn
	sql  string
	args []any
}

func (r *playerPlanRecorder) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	r.sql, r.args = sql, args
	return r.Conn.Query(ctx, sql, args...)
}

type playerQueryPlan struct {
	Plan          playerPlanNode `json:"Plan"`
	ExecutionTime float64        `json:"Execution Time"`
}

type playerPlanNode struct {
	Relation string           `json:"Relation Name"`
	Rows     float64          `json:"Actual Rows"`
	Loops    float64          `json:"Actual Loops"`
	Plans    []playerPlanNode `json:"Plans"`
}

func (p playerPlanNode) profileReads() float64 {
	var reads float64
	if p.Relation == "player_profiles" {
		reads += p.Rows * p.Loops
	}
	for _, child := range p.Plans {
		reads += child.profileReads()
	}
	return reads
}

func explainPlayerPage(t *testing.T, recorder *playerPlanRecorder) playerQueryPlan {
	t.Helper()
	ctx := t.Context()
	var name string
	var generic, custom int64
	err := recorder.Conn.QueryRow(ctx,
		"SELECT name, generic_plans, custom_plans FROM pg_prepared_statements WHERE statement = $1",
		recorder.sql).Scan(&name, &generic, &custom)
	var raw []byte
	if err == nil {
		t.Logf("prepared statement plans: %d generic, %d custom", generic, custom)
		// These literals match the fixed fixture's last-seen request. EXPLAIN
		// EXECUTE inspects the cached statement, including its plan history.
		explain := fmt.Sprintf(`EXPLAIN (ANALYZE, FORMAT JSON) EXECUTE %s
			('%s', '', 'any', '{}', '{}', NULL, NULL, NULL, NULL, NULL, NULL, 'last_seen', 'desc', 0, 50)`,
			pgx.Identifier{name}.Sanitize(), playerFixtureUUID(1).String())
		err = recorder.Conn.QueryRow(ctx, explain).Scan(&raw)
	} else {
		require.ErrorIs(t, err, pgx.ErrNoRows)
		err = recorder.Conn.QueryRow(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+recorder.sql, recorder.args...).Scan(&raw)
	}
	require.NoError(t, err)
	var plans []playerQueryPlan
	require.NoError(t, json.Unmarshal(raw, &plans))
	require.Len(t, plans, 1)
	return plans[0]
}

func seedPlayerPlanFixture(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	statements := []string{
		`INSERT INTO mc_networks (id, name) VALUES ('00000000-0000-0000-0000-000000000001', 'player-plan-test')`,
		`INSERT INTO global_players (id)
		 SELECT ('00000000-0000-0000-0000-' || lpad(i::text, 12, '0'))::uuid
		 FROM generate_series(1, 100000) i`,
		`INSERT INTO network_players (network_id, player_id, first_seen, last_seen, online_time_seconds)
		 SELECT '00000000-0000-0000-0000-000000000001',
		 ('00000000-0000-0000-0000-' || lpad(i::text, 12, '0'))::uuid,
		 '2026-01-01'::timestamptz + i * interval '1 second',
		 '2026-01-01'::timestamptz + i * interval '1 second', i
		 FROM generate_series(1, 100000) i`,
		`INSERT INTO player_profiles (player_id, name)
		 SELECT id, 'Player' || right(id::text, 10) FROM global_players`,
		`VACUUM ANALYZE network_players`,
		`VACUUM ANALYZE player_profiles`,
		`VACUUM ANALYZE global_players`,
	}
	for _, statement := range statements {
		_, err := conn.Exec(t.Context(), statement)
		require.NoError(t, err)
	}
}
