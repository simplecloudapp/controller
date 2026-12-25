package reconciliation

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/logger"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	planner "controller-v2/internal/reconciler"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReconcileNetworkDeletesAStuckQueuedServerWithoutStartingIt(t *testing.T) {
	_ = logger.Get()
	f := newNetworkReconcileFixture(t)
	stuck := f.groupServer(20, util.ServerStateQueued)
	stuck.UpdatedAt = pgtype.Timestamptz{Time: time.Now().Add(-planner.StuckServerTimeout - time.Minute), Valid: true}
	f.servers = []util.ServerWithMetrics{{Server: stuck}}
	database := &stuckServerDeletionExecutor{telemetry: f.telemetry}
	f.executor.scopeFactory = networkscope.NewFactory(database, nil)

	require.NoError(t, f.executor.reconcileNetwork(t.Context(), f.info()))

	assert.Equal(t, []pgtype.UUID{stuck.ID}, database.deletedIDs)
	assert.Zero(t, f.communicator.dispatches, "the plan must not start the deleted server")
	assert.Empty(t, f.registration.params)
	assert.Equal(t, int64(1), eventIntegerField(t, f.telemetry.event, "deleted_stuck_servers"))
	f.assertOutcome(t, "success", "")
}

func TestReconcileNetworkKeepsStuckServersWhileNATSIsDisconnected(t *testing.T) {
	f := newNetworkReconcileFixture(t)
	stuck := f.groupServer(20, util.ServerStateStopping)
	stuck.UpdatedAt = pgtype.Timestamptz{Time: time.Now().Add(-planner.StuckServerTimeout - time.Minute), Valid: true}
	f.servers = []util.ServerWithMetrics{{Server: stuck}}
	database := &stuckServerDeletionExecutor{telemetry: f.telemetry}
	f.executor.scopeFactory = networkscope.NewFactory(database, nil)
	f.executor.serverDeleter.OnNATSDisconnected()

	require.NoError(t, f.executor.reconcileNetwork(t.Context(), f.info()))

	assert.Empty(t, database.deletedIDs)
	assert.Equal(t, 1, f.communicator.dispatches)
}

// stuckServerDeletionExecutor deletes every server it is asked to and has no
// server groups, so the deleted server goes unannounced.
type stuckServerDeletionExecutor struct {
	telemetry  *recordingNetworkTelemetry
	deletedIDs []pgtype.UUID
}

func (e *stuckServerDeletionExecutor) Exec(ctx context.Context, query string, args ...interface{}) (pgconn.CommandTag, error) {
	if !strings.Contains(query, "DELETE FROM servers") {
		return pgconn.CommandTag{}, fmt.Errorf("unexpected exec: %s", query)
	}
	e.telemetry.event = wideevent.FromContext(ctx)
	e.deletedIDs = append(e.deletedIDs, args[0].(pgtype.UUID))
	return pgconn.NewCommandTag("DELETE 1"), nil
}

func (e *stuckServerDeletionExecutor) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, pgx.ErrNoRows
}

func (e *stuckServerDeletionExecutor) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return noRow{}
}

type noRow struct{}

func (noRow) Scan(...interface{}) error { return pgx.ErrNoRows }
