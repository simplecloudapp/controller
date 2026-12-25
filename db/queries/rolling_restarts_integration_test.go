//go:build integration

package queries_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func TestRollingRestartPersistenceAndLifecycle(t *testing.T) {
	ctx := t.Context()
	database, cleanup, err := integrationEnvironment.CloneDatabase(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	network := mustUUID("10000000-0000-0000-0000-000000000001")
	otherNetwork := mustUUID("10000000-0000-0000-0000-000000000002")
	group := mustUUID("20000000-0000-0000-0000-000000000001")
	otherGroup := mustUUID("20000000-0000-0000-0000-000000000002")
	require.NoError(t, seedTargets(ctx, database.DB(), network, otherNetwork, group, otherGroup,
		mustUUID("30000000-0000-0000-0000-000000000001"), mustUUID("30000000-0000-0000-0000-000000000002")))

	// A committed restart survives the originating connection without any cache dependency.
	connection, err := pgxpool.New(ctx, database.URL())
	require.NoError(t, err)
	t.Cleanup(connection.Close)
	scope, err := networkscope.NewFactory(connection, nil).ForNetworkUUID(network)
	require.NoError(t, err)
	queries := scope.Queries()
	cutoff := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Microsecond)
	require.NoError(t, queries.StartRollingRestart(ctx, group))
	var startAge float64
	require.NoError(t, database.DB().QueryRow(ctx, `SELECT EXTRACT(EPOCH FROM statement_timestamp() - started_at)::float8 FROM rolling_restarts WHERE mc_network_id = $1 AND server_group_id = $2`, network, group).Scan(&startAge))
	require.GreaterOrEqual(t, startAge, float64(0))
	require.Less(t, startAge, float64(10), "start timestamp must come from the database clock")
	_, err = database.DB().Exec(ctx, `UPDATE rolling_restarts SET started_at = $3 WHERE mc_network_id = $1 AND server_group_id = $2`, network, group, cutoff)
	require.NoError(t, err)
	connection.Close()
	connection, err = pgxpool.New(ctx, database.URL())
	require.NoError(t, err)
	t.Cleanup(connection.Close)
	scope, err = networkscope.NewFactory(connection, nil).ForNetworkUUID(network)
	require.NoError(t, err)
	queries = scope.Queries()
	otherScope, err := networkscope.NewFactory(connection, nil).ForNetworkUUID(otherNetwork)
	require.NoError(t, err)
	otherQueries := otherScope.Queries()
	observed, err := queries.GetRollingRestart(ctx, group)
	require.NoError(t, err)
	require.True(t, observed.StartedAt.Time.Equal(cutoff), "restart must survive beyond the former one-hour TTL")
	require.True(t, observed.ID.Valid)

	_, err = otherQueries.GetRollingRestart(ctx, group)
	require.ErrorIs(t, err, pgx.ErrNoRows)
	require.NoError(t, otherQueries.DeleteRollingRestart(ctx, group))
	completed, err := db.New(connection).CompleteRollingRestart(ctx, db.CompleteRollingRestartParams{McNetworkID: otherNetwork, ServerGroupID: group, ID: observed.ID})
	require.NoError(t, err)
	require.Zero(t, completed)
	err = otherQueries.StartRollingRestart(ctx, group)
	var constraintErr *pgconn.PgError
	require.ErrorAs(t, err, &constraintErr)
	require.Equal(t, "23503", constraintErr.Code, "cannot attach a foreign group's restart to another network")

	startAtCutoff := func() db.RollingRestart {
		t.Helper()
		require.NoError(t, queries.StartRollingRestart(ctx, group))
		_, err := database.DB().Exec(ctx, `UPDATE rolling_restarts SET started_at = $3 WHERE mc_network_id = $1 AND server_group_id = $2`, network, group, cutoff)
		require.NoError(t, err)
		restart, err := queries.GetRollingRestart(ctx, group)
		require.NoError(t, err)
		return restart
	}

	// Every live old-server state blocks completion, including STOPPING and QUEUED.
	serverID := mustUUID("40000000-0000-0000-0000-000000000001")
	_, err = database.DB().Exec(ctx, `INSERT INTO servers
        (id, mc_network_id, server_group_id, numerical_id, min_memory, max_memory, max_players, state, created_at)
        VALUES ($1, $2, $3, 1, 512, 1024, 20, 'AVAILABLE', $4)`, serverID, network, group, cutoff.Add(-time.Minute))
	require.NoError(t, err)
	for _, serverState := range []string{"QUEUED", "PREPARING", "STARTING", "AVAILABLE", "STOPPING"} {
		_, err = database.DB().Exec(ctx, `UPDATE servers SET state = $2 WHERE id = $1`, serverID, serverState)
		require.NoError(t, err)
		completed, err = db.New(connection).CompleteRollingRestart(ctx, db.CompleteRollingRestartParams{McNetworkID: network, ServerGroupID: group, ID: observed.ID})
		require.NoError(t, err)
		require.Zero(t, completed, serverState)
	}
	for _, serverState := range []string{"STOPPED", "CLEANUP"} {
		observed = startAtCutoff()
		_, err = database.DB().Exec(ctx, `UPDATE servers SET state = $2 WHERE id = $1`, serverID, serverState)
		require.NoError(t, err)
		completed, err = db.New(connection).CompleteRollingRestart(ctx, db.CompleteRollingRestartParams{McNetworkID: network, ServerGroupID: group, ID: observed.ID})
		require.NoError(t, err)
		require.Equal(t, int64(1), completed, serverState)
		_, err = queries.GetRollingRestart(ctx, group)
		require.ErrorIs(t, err, pgx.ErrNoRows)
	}

	// Even an identical cutoff gets a fresh operation ID; stale completion is harmless.
	old := startAtCutoff()
	newer := startAtCutoff()
	require.NotEqual(t, old.ID, newer.ID)
	completed, err = db.New(connection).CompleteRollingRestart(ctx, db.CompleteRollingRestartParams{McNetworkID: network, ServerGroupID: group, ID: old.ID})
	require.NoError(t, err)
	require.Zero(t, completed)
	// A server created exactly at the cutoff belongs to the new generation.
	_, err = database.DB().Exec(ctx, `UPDATE servers SET state = 'AVAILABLE', created_at = $2 WHERE id = $1`, serverID, cutoff)
	require.NoError(t, err)
	completed, err = db.New(connection).CompleteRollingRestart(ctx, db.CompleteRollingRestartParams{McNetworkID: network, ServerGroupID: group, ID: newer.ID})
	require.NoError(t, err)
	require.Equal(t, int64(1), completed)

	// Cancellation is durable and idempotent, and a later restart can be requested.
	require.NoError(t, queries.StartRollingRestart(ctx, group))
	require.NoError(t, queries.DeleteRollingRestart(ctx, group))
	require.NoError(t, queries.DeleteRollingRestart(ctx, group))
	_, err = queries.GetRollingRestart(ctx, group)
	require.ErrorIs(t, err, pgx.ErrNoRows)
	require.NoError(t, queries.StartRollingRestart(ctx, group))
	// Remove the server so its own FK does not prevent deleting the group.
	_, err = database.DB().Exec(ctx, `DELETE FROM servers WHERE id = $1`, serverID)
	require.NoError(t, err)
	_, err = database.DB().Exec(ctx, `DELETE FROM server_groups WHERE id = $1`, group)
	require.NoError(t, err)
	_, err = queries.GetRollingRestart(ctx, group)
	require.ErrorIs(t, err, pgx.ErrNoRows, "deleting a group cascades to its restart")
}

func TestRollingRestartMigrationIsReversible(t *testing.T) {
	database, cleanup, err := integrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	migration, err := os.ReadFile("../migrations/20260904120000_add_rolling_restarts.sql")
	require.NoError(t, err)
	up, down, found := strings.Cut(string(migration), "-- migrate:down")
	require.True(t, found)
	_, err = database.DB().Exec(t.Context(), down)
	require.NoError(t, err)
	_, err = database.DB().Exec(t.Context(), up)
	require.NoError(t, err)
	var count int
	require.NoError(t, database.DB().QueryRow(t.Context(), "SELECT count(*) FROM rolling_restarts").Scan(&count))
	require.Zero(t, count)
}

func TestGetRollingRestartsForNetworksBatchesAndOrdersOnlyRequestedNetworks(t *testing.T) {
	ctx := t.Context()
	database, cleanup, err := integrationEnvironment.CloneDatabase(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	networkOne := mustUUID("10000000-0000-0000-0000-000000000001")
	networkTwo := mustUUID("10000000-0000-0000-0000-000000000002")
	excludedNetwork := mustUUID("10000000-0000-0000-0000-000000000003")
	groupOne := mustUUID("20000000-0000-0000-0000-000000000001")
	groupTwo := mustUUID("20000000-0000-0000-0000-000000000002")
	groupThree := mustUUID("20000000-0000-0000-0000-000000000003")
	excludedGroup := mustUUID("20000000-0000-0000-0000-000000000004")
	require.NoError(t, seedTargets(ctx, database.DB(), networkOne, networkTwo, groupOne, groupTwo,
		mustUUID("30000000-0000-0000-0000-000000000001"), mustUUID("30000000-0000-0000-0000-000000000002")))
	_, err = database.DB().Exec(ctx, `INSERT INTO mc_networks (id, name) VALUES ($1, 'excluded')`, excludedNetwork)
	require.NoError(t, err)
	for _, target := range [][2]pgtype.UUID{{groupThree, networkOne}, {excludedGroup, excludedNetwork}} {
		_, err = database.DB().Exec(ctx, `INSERT INTO server_groups
   (id, mc_network_id, name, type, min_memory, max_memory, max_players, deployment_strategy, source_type, image)
   VALUES ($1, $2, 'extra-group', 'STATIC', 512, 1024, 20, 'REPLACE', 'image', 'example/image')`, target[0], target[1])
		require.NoError(t, err)
	}
	queries := db.New(database.DB())
	for _, target := range [][2]pgtype.UUID{{excludedGroup, excludedNetwork}, {groupTwo, networkTwo}, {groupThree, networkOne}, {groupOne, networkOne}} {
		require.NoError(t, queries.StartRollingRestart(ctx, db.StartRollingRestartParams{McNetworkID: target[1], ServerGroupID: target[0]}))
	}
	rows, err := queries.GetRollingRestartsForNetworks(ctx, []pgtype.UUID{networkTwo, networkOne})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	require.Equal(t, []pgtype.UUID{networkOne, networkOne, networkTwo}, []pgtype.UUID{rows[0].McNetworkID, rows[1].McNetworkID, rows[2].McNetworkID})
	require.Equal(t, []pgtype.UUID{groupOne, groupThree, groupTwo}, []pgtype.UUID{rows[0].ServerGroupID, rows[1].ServerGroupID, rows[2].ServerGroupID})
	for _, row := range rows {
		stored, err := queries.GetRollingRestart(ctx, db.GetRollingRestartParams{McNetworkID: row.McNetworkID, ServerGroupID: row.ServerGroupID})
		require.NoError(t, err)
		require.Equal(t, stored, row, "batch read must preserve the operation ID and cutoff")
	}
	rows, err = queries.GetRollingRestartsForNetworks(ctx, []pgtype.UUID{})
	require.NoError(t, err)
	require.Empty(t, rows, "an empty assignment must not load other networks' operations")
}
