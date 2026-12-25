package reconciliation

import (
	"context"
	"errors"
	"testing"
	"time"

	"controller-v2/internal/allocation"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	planner "controller-v2/internal/reconciler"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrepareNetworkReconcileInputUsesLoadedRollingRestarts(t *testing.T) {
	network := db.McNetwork{ID: testPGUUID(3)}
	groups := []db.ServerGroup{
		{ID: testPGUUID(4), McNetworkID: network.ID, ScalingConfig: []byte(`{"scaling_mode":"SLOTS"}`)},
		{ID: testPGUUID(5), McNetworkID: network.ID, ScalingConfig: []byte(`{"scaling_mode":"SLOTS"}`)},
		{ID: testPGUUID(6), McNetworkID: network.ID, ScalingConfig: []byte(`{"scaling_mode":"SLOTS"}`)},
	}
	restarts := []db.RollingRestart{
		{ID: testPGUUID(7), McNetworkID: network.ID, ServerGroupID: groups[0].ID,
			StartedAt: pgtype.Timestamptz{Time: time.Date(2026, 9, 4, 1, 0, 0, 0, time.UTC), Valid: true}},
		{ID: testPGUUID(8), McNetworkID: network.ID, ServerGroupID: groups[1].ID},
		// A foreign network's operation must not override this network's group.
		{ID: testPGUUID(9), McNetworkID: testPGUUID(10), ServerGroupID: groups[0].ID},
	}
	info := util.NewNetworkInfo(network, nil, groups, nil, nil, nil, nil, nil, nil, restarts)
	preparation := prepareNetworkReconcileInput(info)

	require.Empty(t, preparation.groupPreparationErrors)
	require.Len(t, preparation.reconcileInput.Groups, 3)
	assert.Equal(t, &restarts[0], preparation.reconcileInput.Groups[0].RollingRestart)
	assert.Equal(t, &restarts[1], preparation.reconcileInput.Groups[1].RollingRestart)
	assert.Nil(t, preparation.reconcileInput.Groups[2].RollingRestart)
}

type rollingRestartCompleterStub struct {
	complete func(context.Context, db.CompleteRollingRestartParams) (int64, error)
}

func (s rollingRestartCompleterStub) CompleteRollingRestart(ctx context.Context, params db.CompleteRollingRestartParams) (int64, error) {
	return s.complete(ctx, params)
}

func TestCompleteRollingRestartsUsesObservedOperationIDs(t *testing.T) {
	network := db.McNetwork{ID: testPGUUID(1)}
	restarts := []db.RollingRestart{
		{ID: testPGUUID(2), McNetworkID: network.ID, ServerGroupID: testPGUUID(3)},
		{ID: testPGUUID(4), McNetworkID: network.ID, ServerGroupID: testPGUUID(5)},
		{ID: testPGUUID(6), McNetworkID: testPGUUID(7), ServerGroupID: testPGUUID(8)},
	}
	info := util.NewNetworkInfo(network, nil, nil, nil, nil, nil, nil, nil, nil, restarts)
	backendErr := errors.New("database unavailable")
	for _, tc := range []struct {
		name          string
		err           error
		wantCompleted int
	}{
		{name: "one complete and one still running", wantCompleted: 1},
		{name: "partial completion before failure", err: backendErr, wantCompleted: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []db.CompleteRollingRestartParams
			ctx := t.Context()
			executor := &Executor{database: DatabaseDependencies{RollingRestartCompleter: rollingRestartCompleterStub{
				complete: func(gotCtx context.Context, params db.CompleteRollingRestartParams) (int64, error) {
					assert.Equal(t, ctx, gotCtx)
					calls = append(calls, params)
					if len(calls) == 1 {
						return 1, nil
					}
					return 0, tc.err
				},
			}}}
			completed, err := executor.completeRollingRestarts(ctx, info)
			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.wantCompleted, completed)
			assert.Equal(t, []db.CompleteRollingRestartParams{
				{McNetworkID: network.ID, ServerGroupID: restarts[0].ServerGroupID, ID: restarts[0].ID},
				{McNetworkID: network.ID, ServerGroupID: restarts[1].ServerGroupID, ID: restarts[1].ID},
			}, calls)
			assert.Equal(t, restarts, info.GetRollingRestarts(), "completion does not mutate planning inputs")
		})
	}
}

func TestReconcileNetworkReportsCompletionFailure(t *testing.T) {
	f := newNetworkReconcileFixture(t)
	backendErr := errors.New("database unavailable")
	f.restarts = []db.RollingRestart{
		{ID: testPGUUID(80), McNetworkID: f.network.ID, ServerGroupID: f.groups[0].ID},
		{ID: testPGUUID(81), McNetworkID: f.network.ID, ServerGroupID: testPGUUID(82)},
	}
	f.executor.database.RollingRestartCompleter = rollingRestartCompleterStub{
		complete: func(ctx context.Context, params db.CompleteRollingRestartParams) (int64, error) {
			f.telemetry.event = wideevent.FromContext(ctx)
			if params.ID == f.restarts[0].ID {
				return 1, nil
			}
			return 0, backendErr
		},
	}
	err := f.executor.reconcileNetwork(t.Context(), f.info())
	require.ErrorIs(t, err, backendErr)
	assert.Equal(t, int64(1), eventIntegerField(t, f.telemetry.event, "completed_rolling_restarts"))
	assert.Empty(t, f.registration.params)
	assert.Zero(t, f.telemetry.groupMetrics)
	assert.Zero(t, f.communicator.dispatches)
	assert.Zero(t, f.telemetry.networkMetrics)
	f.assertOutcome(t, "error", "complete_rolling_restarts_failed")
}

func TestCompletedRollingRestartIsNotNoop(t *testing.T) {
	executor := &Executor{}
	info := networkReconcileInfoOnly()
	for _, completed := range []int{0, 1} {
		event := newNetworkReconcileEvent(info.GetNetwork())
		executor.recordDetails(event, info, 0, completed, planner.ReconcilePlan{}, networkServerStartResult{
			allocationResult: &allocation.Result{},
		})
		assert.Equal(t, completed == 0, wideEventMap(t, event)["is_noop"])
	}
}
