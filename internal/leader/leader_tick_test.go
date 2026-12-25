package leader_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"controller-v2/internal/controller"
	"controller-v2/internal/db"
	"controller-v2/internal/leader"
	"controller-v2/internal/logger"
	"controller-v2/internal/network/assigner"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

var leaderTickLogs bytes.Buffer

func TestMain(m *testing.M) {
	logger.InitializeWithWriter("debug", &leaderTickLogs)
	os.Exit(m.Run())
}

type recordedCall struct {
	name             string
	tickContextValue any
}

type callRecorder struct {
	calls []recordedCall
}

func (r *callRecorder) record(ctx context.Context, name string) {
	r.calls = append(r.calls, recordedCall{
		name:             name,
		tickContextValue: ctx.Value(tickContextKey{}),
	})
}

type fakeInactiveNetworkUnassigner struct {
	recorder *callRecorder
	err      error
	after    func()
}

func (f *fakeInactiveNetworkUnassigner) UnassignControllersFromInactiveNetworks(ctx context.Context) error {
	f.recorder.record(ctx, "unassign inactive networks")
	if f.after != nil {
		f.after()
	}
	return f.err
}

type fakeInactiveControllerCleaner struct {
	recorder *callRecorder
	err      error
}

func (f *fakeInactiveControllerCleaner) CleanupInactiveControllers(ctx context.Context) error {
	f.recorder.record(ctx, "clean inactive controllers")
	return f.err
}

type fakeNetworkControllerAssigner struct {
	recorder         *callRecorder
	networks         []db.McNetwork
	networkLookupErr error
	controllerErr    error
	assignmentErr    error
}

func (f *fakeNetworkControllerAssigner) GetUnassignedNetworksWithActiveHosts(ctx context.Context) ([]db.McNetwork, error) {
	f.recorder.record(ctx, "look up unassigned networks")
	return f.networks, f.networkLookupErr
}

func (f *fakeNetworkControllerAssigner) GetControllerWithLeastNetworks(ctx context.Context) (db.Controller, error) {
	f.recorder.record(ctx, "look up assignment controller")
	return db.Controller{ID: "controller-1"}, f.controllerErr
}

func (f *fakeNetworkControllerAssigner) AssignControllerToNetwork(
	ctx context.Context,
	_ db.AssignControllerToNetworkParams,
) (int64, error) {
	f.recorder.record(ctx, "process network assignment")
	return 1, f.assignmentErr
}

type fakeTargetedVersionSyncJob struct {
	recorder *callRecorder
	ran      bool
	err      error
	calls    int
	after    func()
}

func (f *fakeTargetedVersionSyncJob) RunIfDue(ctx context.Context) (bool, error) {
	f.calls++
	f.recorder.record(ctx, "sync targeted version")
	if f.after != nil {
		f.after()
	}
	return f.ran, f.err
}

type fakeAuditRetentionJob struct {
	recorder *callRecorder
	ran      bool
	err      error
	calls    int
}

func (f *fakeAuditRetentionJob) RunIfDue(ctx context.Context) (bool, error) {
	f.calls++
	f.recorder.record(ctx, "delete expired audit events")
	return f.ran, f.err
}

type fakeScheduledRestartJob struct {
	recorder *callRecorder
	ran      bool
	err      error
}

func (f *fakeScheduledRestartJob) RunIfDue(ctx context.Context) (bool, error) {
	f.recorder.record(ctx, "run scheduled restarts")
	return f.ran, f.err
}

func TestExecuteTickRunsScheduledRestartsAfterAuditRetentionAndReportsItsError(t *testing.T) {
	recorder := &callRecorder{}
	assignment := &fakeNetworkControllerAssigner{recorder: recorder, networks: oneNetwork()}
	controllerAssigner := assigner.NewControllerAssigner(
		&fakeInactiveNetworkUnassigner{recorder: recorder},
		assignment,
		"controller-1",
	)
	manager := controller.NewManager(&fakeInactiveControllerCleaner{recorder: recorder}, "controller-1")
	tick := leader.NewTick(
		controllerAssigner,
		manager,
		&fakeTargetedVersionSyncJob{recorder: recorder},
		&fakeAuditRetentionJob{recorder: recorder},
		&fakeScheduledRestartJob{recorder: recorder, ran: true, err: errors.New("stop failed")},
	)
	ctx := context.WithValue(t.Context(), tickContextKey{}, "leader tick context")
	leaderTickLogs.Reset()

	tick.ExecuteTick(ctx)

	wantCalls := append(allTickCalls(), "delete expired audit events", "run scheduled restarts")
	require.Equal(t, wantCalls, recordedCallNames(recorder))
	requireContextsCarryTickValue(t, recorder)
	entry := requireLeaderTickLog(t)
	require.Equal(t, "error", entry.Outcome)
	require.Equal(t, []string{"scheduled_restarts: stop failed"}, entry.AllErrors)
	require.NotNil(t, entry.ScheduledRestartsRan)
	require.True(t, *entry.ScheduledRestartsRan)
}

func TestExecuteTickRunsAuditRetentionAfterVersionSyncAndLogsIt(t *testing.T) {
	recorder := &callRecorder{}
	assignment := &fakeNetworkControllerAssigner{recorder: recorder, networks: oneNetwork()}
	syncJob := &fakeTargetedVersionSyncJob{recorder: recorder}
	retentionJob := &fakeAuditRetentionJob{recorder: recorder, ran: true}
	tick := newTickWithRetention(recorder, nil, nil, assignment, syncJob, retentionJob)
	ctx := context.WithValue(t.Context(), tickContextKey{}, "leader tick context")
	leaderTickLogs.Reset()

	tick.ExecuteTick(ctx)

	require.Equal(t, append(allTickCalls(), "delete expired audit events"), recordedCallNames(recorder))
	require.Equal(t, 1, retentionJob.calls)
	requireContextsCarryTickValue(t, recorder)
	entry := requireLeaderTickLog(t)
	require.Equal(t, "success", entry.Outcome)
	require.NotNil(t, entry.AuditRetentionRan)
	require.True(t, *entry.AuditRetentionRan)
}

func TestExecuteTickOmitsAuditRetentionRanWhenNotDue(t *testing.T) {
	recorder := &callRecorder{}
	retentionJob := &fakeAuditRetentionJob{recorder: recorder}
	tick := newTickWithRetention(recorder, nil, nil, &fakeNetworkControllerAssigner{recorder: recorder}, nil, retentionJob)
	leaderTickLogs.Reset()

	tick.ExecuteTick(t.Context())

	require.Equal(t, 1, retentionJob.calls)
	entry := requireLeaderTickLog(t)
	require.Equal(t, "success", entry.Outcome)
	require.Nil(t, entry.AuditRetentionRan)
}

func TestExecuteTickRunsAuditRetentionAfterEarlierFailuresAndReportsItsError(t *testing.T) {
	recorder := &callRecorder{}
	assignment := &fakeNetworkControllerAssigner{recorder: recorder}
	syncJob := &fakeTargetedVersionSyncJob{recorder: recorder, err: errors.New("sync failed")}
	retentionJob := &fakeAuditRetentionJob{recorder: recorder, ran: true, err: errors.New("delete failed")}
	tick := newTickWithRetention(recorder, errors.New("unassign failed"), nil, assignment, syncJob, retentionJob)
	leaderTickLogs.Reset()

	tick.ExecuteTick(t.Context())

	require.Equal(t, 1, retentionJob.calls)
	entry := requireLeaderTickLog(t)
	require.Equal(t, "error", entry.Outcome)
	require.Equal(t, "unassign_inactive_networks: unassign failed", entry.ErrorMessage)
	require.Equal(t, []string{
		"unassign_inactive_networks: unassign failed",
		"sync_targeted_serverhost_version: sync failed",
		"audit_retention: delete failed",
	}, entry.AllErrors)
	require.NotNil(t, entry.AuditRetentionRan)
	require.True(t, *entry.AuditRetentionRan)
}

func TestExecuteTickSkipsAuditRetentionWhenCanceledBeforeIt(t *testing.T) {
	recorder := &callRecorder{}
	ctx, cancel := context.WithCancel(t.Context())
	syncJob := &fakeTargetedVersionSyncJob{recorder: recorder, after: cancel}
	retentionJob := &fakeAuditRetentionJob{recorder: recorder}
	tick := newTickWithRetention(recorder, nil, nil, &fakeNetworkControllerAssigner{recorder: recorder}, syncJob, retentionJob)
	leaderTickLogs.Reset()

	tick.ExecuteTick(ctx)

	require.Zero(t, retentionJob.calls)
	entry := requireLeaderTickLog(t)
	require.Equal(t, "error", entry.Outcome)
	require.Equal(t, "leader_tick_context: context canceled", entry.ErrorMessage)
}

func TestExecuteTickRunsMaintenanceStepsInOrderAndPropagatesContext(t *testing.T) {
	recorder := &callRecorder{}
	assignment := &fakeNetworkControllerAssigner{
		recorder: recorder,
		networks: []db.McNetwork{{
			ID:   pgtype.UUID{Bytes: [16]byte{1}, Valid: true},
			Name: "network-1",
		}},
	}
	syncJob := &fakeTargetedVersionSyncJob{
		recorder: recorder,
		ran:      true,
	}
	tick := newTick(recorder, nil, nil, assignment, syncJob)
	ctx := context.WithValue(t.Context(), tickContextKey{}, "leader tick context")
	leaderTickLogs.Reset()

	tick.ExecuteTick(ctx)

	require.Equal(t, []string{
		"unassign inactive networks",
		"clean inactive controllers",
		"look up unassigned networks",
		"look up assignment controller",
		"process network assignment",
		"sync targeted version",
	}, recordedCallNames(recorder))
	require.Equal(t, 1, syncJob.calls)
	requireContextsCarryTickValue(t, recorder)

	entry := requireLeaderTickLog(t)
	require.Equal(t, "success", entry.Outcome)
	require.NotNil(t, entry.TargetedVersionSyncRan)
	require.True(t, *entry.TargetedVersionSyncRan)
}

func TestExecuteTickContinuesAfterEarlierStepFailures(t *testing.T) {
	testCases := []struct {
		name             string
		unassignErr      error
		cleanupErr       error
		networkLookupErr error
		controllerErr    error
		assignmentErr    error
		syncRan          bool
		syncErr          error
		wantCalls        []string
		wantErrorMessage string
		wantAllErrors    []string
	}{
		{
			name:             "unassign inactive networks",
			unassignErr:      errors.New("unassign failed"),
			wantCalls:        allTickCalls(),
			wantErrorMessage: "unassign_inactive_networks: unassign failed",
		},
		{
			name:             "clean inactive controllers",
			cleanupErr:       errors.New("cleanup failed"),
			wantCalls:        allTickCalls(),
			wantErrorMessage: "cleanup_inactive_controllers: cleanup failed",
		},
		{
			name:             "look up networks for assignment",
			networkLookupErr: errors.New("network lookup failed"),
			wantCalls: []string{
				"unassign inactive networks",
				"clean inactive controllers",
				"look up unassigned networks",
				"sync targeted version",
			},
			wantErrorMessage: "assign_networks: network lookup failed",
		},
		{
			name:          "look up controller for assignment",
			controllerErr: errors.New("controller lookup failed"),
			wantCalls: []string{
				"unassign inactive networks",
				"clean inactive controllers",
				"look up unassigned networks",
				"look up assignment controller",
				"sync targeted version",
			},
			wantErrorMessage: "assign_networks: controller lookup failed",
		},
		{
			name:             "process network assignment",
			assignmentErr:    errors.New("assignment failed"),
			wantCalls:        allTickCalls(),
			wantErrorMessage: "assign_networks: assignment failed",
		},
		{
			name:             "multiple steps including targeted sync",
			unassignErr:      errors.New("unassign failed"),
			cleanupErr:       errors.New("cleanup failed"),
			networkLookupErr: errors.New("network lookup failed"),
			syncRan:          true,
			syncErr:          errors.New("sync failed"),
			wantCalls: []string{
				"unassign inactive networks",
				"clean inactive controllers",
				"look up unassigned networks",
				"sync targeted version",
			},
			wantErrorMessage: "unassign_inactive_networks: unassign failed",
			wantAllErrors: []string{
				"unassign_inactive_networks: unassign failed",
				"cleanup_inactive_controllers: cleanup failed",
				"assign_networks: network lookup failed",
				"sync_targeted_serverhost_version: sync failed",
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := &callRecorder{}
			assignment := &fakeNetworkControllerAssigner{
				recorder:         recorder,
				networks:         oneNetwork(),
				networkLookupErr: testCase.networkLookupErr,
				controllerErr:    testCase.controllerErr,
				assignmentErr:    testCase.assignmentErr,
			}
			syncJob := &fakeTargetedVersionSyncJob{
				recorder: recorder,
				ran:      testCase.syncRan,
				err:      testCase.syncErr,
			}
			tick := newTick(
				recorder,
				testCase.unassignErr,
				testCase.cleanupErr,
				assignment,
				syncJob,
			)
			ctx := context.WithValue(t.Context(), tickContextKey{}, "leader tick context")
			leaderTickLogs.Reset()

			tick.ExecuteTick(ctx)

			require.Equal(t, testCase.wantCalls, recordedCallNames(recorder))
			require.Equal(t, 1, syncJob.calls)
			requireContextsCarryTickValue(t, recorder)

			entry := requireLeaderTickLog(t)
			require.Equal(t, "error", entry.Outcome)
			require.Equal(t, "leader_tick_errors", entry.ErrorType)
			require.Equal(t, testCase.wantErrorMessage, entry.ErrorMessage)
			if testCase.wantAllErrors != nil {
				require.Equal(t, testCase.wantAllErrors, entry.AllErrors)
				require.NotNil(t, entry.TargetedVersionSyncRan)
				require.True(t, *entry.TargetedVersionSyncRan)
			}
		})
	}
}

func TestExecuteTickSupportsNilTargetedVersionSyncJob(t *testing.T) {
	recorder := &callRecorder{}
	assignment := &fakeNetworkControllerAssigner{recorder: recorder}
	tick := newTick(recorder, nil, nil, assignment, nil)
	ctx := context.WithValue(t.Context(), tickContextKey{}, "leader tick context")
	leaderTickLogs.Reset()

	tick.ExecuteTick(ctx)

	require.Equal(t, []string{
		"unassign inactive networks",
		"clean inactive controllers",
		"look up unassigned networks",
	}, recordedCallNames(recorder))
	requireContextsCarryTickValue(t, recorder)
	require.Equal(t, "success", requireLeaderTickLog(t).Outcome)
}

func TestExecuteTickStopsBetweenMajorStepsWhenCanceled(t *testing.T) {
	recorder := &callRecorder{}
	ctx, cancel := context.WithCancel(context.WithValue(
		t.Context(),
		tickContextKey{},
		"leader tick context",
	))
	controllerAssigner := assigner.NewControllerAssigner(
		&fakeInactiveNetworkUnassigner{recorder: recorder, after: cancel},
		&fakeNetworkControllerAssigner{recorder: recorder},
		"controller-1",
	)
	manager := controller.NewManager(
		&fakeInactiveControllerCleaner{recorder: recorder},
		"controller-1",
	)
	tick := leader.NewTick(
		controllerAssigner,
		manager,
		&fakeTargetedVersionSyncJob{recorder: recorder},
		&fakeAuditRetentionJob{recorder: recorder},
		nil,
	)
	leaderTickLogs.Reset()

	tick.ExecuteTick(ctx)

	require.Equal(t, []string{"unassign inactive networks"}, recordedCallNames(recorder))
	entry := requireLeaderTickLog(t)
	require.Equal(t, "error", entry.Outcome)
	require.Equal(t, "leader_tick_context: context canceled", entry.ErrorMessage)
}

func newTick(
	recorder *callRecorder,
	unassignErr error,
	cleanupErr error,
	assignment *fakeNetworkControllerAssigner,
	syncJob leader.MaintenanceJob,
) *leader.Tick {
	return newTickWithRetention(recorder, unassignErr, cleanupErr, assignment, syncJob, nil)
}

func newTickWithRetention(
	recorder *callRecorder,
	unassignErr error,
	cleanupErr error,
	assignment *fakeNetworkControllerAssigner,
	syncJob leader.MaintenanceJob,
	retentionJob leader.MaintenanceJob,
) *leader.Tick {
	controllerAssigner := assigner.NewControllerAssigner(
		&fakeInactiveNetworkUnassigner{recorder: recorder, err: unassignErr},
		assignment,
		"controller-1",
	)
	manager := controller.NewManager(
		&fakeInactiveControllerCleaner{recorder: recorder, err: cleanupErr},
		"controller-1",
	)
	return leader.NewTick(controllerAssigner, manager, syncJob, retentionJob, nil)
}

func oneNetwork() []db.McNetwork {
	return []db.McNetwork{{
		ID:   pgtype.UUID{Bytes: [16]byte{1}, Valid: true},
		Name: "network-1",
	}}
}

func allTickCalls() []string {
	return []string{
		"unassign inactive networks",
		"clean inactive controllers",
		"look up unassigned networks",
		"look up assignment controller",
		"process network assignment",
		"sync targeted version",
	}
}

func recordedCallNames(recorder *callRecorder) []string {
	names := make([]string, 0, len(recorder.calls))
	for _, call := range recorder.calls {
		names = append(names, call.name)
	}
	return names
}

type tickContextKey struct{}

func requireContextsCarryTickValue(t *testing.T, recorder *callRecorder) {
	t.Helper()
	for _, call := range recorder.calls {
		require.Equal(
			t,
			"leader tick context",
			call.tickContextValue,
			"%q did not receive the tick context",
			call.name,
		)
	}
}

type leaderTickLogEntry struct {
	Message                string   `json:"msg"`
	Outcome                string   `json:"outcome"`
	ErrorType              string   `json:"error_type"`
	ErrorMessage           string   `json:"error_message"`
	TargetedVersionSyncRan *bool    `json:"targeted_version_sync_ran"`
	AuditRetentionRan      *bool    `json:"audit_retention_ran"`
	ScheduledRestartsRan   *bool    `json:"scheduled_restarts_ran"`
	AllErrors              []string `json:"all_errors"`
}

func requireLeaderTickLog(t *testing.T) leaderTickLogEntry {
	t.Helper()
	var found *leaderTickLogEntry
	for _, line := range bytes.Split(leaderTickLogs.Bytes(), []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		var entry leaderTickLogEntry
		require.NoError(t, json.Unmarshal(line, &entry))
		if entry.Message == "leader_tick" {
			found = &entry
		}
	}
	require.NotNil(t, found, "leader_tick log not found in %s", leaderTickLogs.String())
	return *found
}
