//go:build integration

package queries_test

import (
	"context"
	"testing"
	"time"

	"controller-v2/internal/db"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestAssignControllerToNetworkDoesNotOverwriteConcurrentWinner(t *testing.T) {
	database, cleanup, err := integrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err, "clone integration database")
	t.Cleanup(func() {
		require.NoError(t, cleanup(), "clean up integration database")
	})

	const (
		winningController = "controller-a"
		losingController  = "controller-b"
	)
	networkID := pgtype.UUID{Bytes: uuid.MustParse("123e4567-e89b-12d3-a456-426614174001"), Valid: true}
	_, err = database.Pool().Exec(
		t.Context(),
		`INSERT INTO controllers (id) VALUES ($1), ($2)`,
		winningController,
		losingController,
	)
	require.NoError(t, err, "seed controllers")
	_, err = database.Pool().Exec(
		t.Context(),
		`INSERT INTO mc_networks (id, name) VALUES ($1, 'concurrent-assignment')`,
		networkID,
	)
	require.NoError(t, err, "seed unassigned network")

	winnerTransaction, err := database.Pool().Begin(t.Context())
	require.NoError(t, err, "begin winning assignment transaction")
	t.Cleanup(func() {
		rollbackCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		rollbackErr := winnerTransaction.Rollback(rollbackCtx)
		if rollbackErr != nil && rollbackErr != pgx.ErrTxClosed {
			t.Errorf("roll back winning assignment transaction: %v", rollbackErr)
		}
	})

	winnerRows, err := db.New(winnerTransaction).AssignControllerToNetwork(
		t.Context(),
		db.AssignControllerToNetworkParams{
			ID:                   networkID,
			AssignedControllerID: pgtype.Text{String: winningController, Valid: true},
		},
	)
	require.NoError(t, err, "winning controller assigns network")
	require.Equal(t, int64(1), winnerRows, "winning controller must claim the network")

	loserConnection, err := database.Pool().Acquire(t.Context())
	require.NoError(t, err, "acquire losing controller connection")
	t.Cleanup(loserConnection.Release)
	loserPID := loserConnection.Conn().PgConn().PID()
	type assignmentResult struct {
		rows int64
		err  error
	}
	loserDone := make(chan assignmentResult, 1)
	go func() {
		rows, assignErr := db.New(loserConnection).AssignControllerToNetwork(
			t.Context(),
			db.AssignControllerToNetworkParams{
				ID:                   networkID,
				AssignedControllerID: pgtype.Text{String: losingController, Valid: true},
			},
		)
		loserDone <- assignmentResult{rows: rows, err: assignErr}
	}()

	require.Eventually(t, func() bool {
		var blocked bool
		queryErr := database.Pool().QueryRow(
			t.Context(),
			`SELECT cardinality(pg_blocking_pids($1)) > 0`,
			loserPID,
		).Scan(&blocked)
		return queryErr == nil && blocked
	}, 5*time.Second, 10*time.Millisecond, "losing assignment reaches PostgreSQL while winner holds the row lock")

	require.NoError(t, winnerTransaction.Commit(t.Context()), "commit winning assignment")
	loserResult := <-loserDone
	require.NoError(t, loserResult.err, "losing assignment returns without a database error")
	require.Zero(t, loserResult.rows, "losing controller must report an assignment conflict")

	var assignedController string
	err = database.Pool().QueryRow(
		t.Context(),
		`SELECT assigned_controller_id FROM mc_networks WHERE id = $1`,
		networkID,
	).Scan(&assignedController)
	require.NoError(t, err, "read final network assignment")
	require.Equal(t, winningController, assignedController, "loser must not overwrite the concurrent winner")
}
