package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	planner "controller-v2/internal/reconciler"
	"controller-v2/internal/telemetry"
	"controller-v2/internal/wideevent"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

func TestBuildNetworkReconcileReportMergesPreparedGroupsBeforePreparationErrors(t *testing.T) {
	serversGroup := db.ServerGroup{ID: testPGUUID(1), Name: "servers"}
	slotsGroup := db.ServerGroup{ID: testPGUUID(2), Name: "slots"}
	malformedGroup := db.ServerGroup{ID: testPGUUID(3), Name: "malformed"}
	invalidGroup := db.ServerGroup{ID: testPGUUID(4), Name: "invalid"}
	parseErr := errors.New("parse failed")
	validateErr := errors.New("validation failed")
	preparation := networkReconcilePreparation{
		reconcileInput: planner.NetworkReconcileInput{
			Groups: []planner.PreparedGroupReconcileInput{
				{
					Group: serversGroup,
					ScalingConfig: planner.ReconcileScalingConfig{
						Mode: planner.ReconcileScalingModeServers,
					},
				},
				{
					Group: slotsGroup,
					ScalingConfig: planner.ReconcileScalingConfig{
						Mode: planner.ReconcileScalingModeSlots,
					},
				},
			},
		},
		groupPreparationErrors: []groupPreparationError{
			{group: malformedGroup, err: parseErr},
			{group: invalidGroup, err: validateErr},
		},
	}

	report := buildNetworkReconcileReport(preparation, 3)

	assert.Equal(t, NetworkReconcileReport{
		Groups: []GroupReconcileReport{
			{Group: serversGroup, ScalingMode: "SERVERS"},
			{Group: slotsGroup, ScalingMode: "SLOTS"},
			{Group: malformedGroup, Error: parseErr},
			{Group: invalidGroup, Error: validateErr},
		},
		PersistentServerCount: 3,
	}, report)
}

func TestGroupReconcileErrorDetailsCountCapAndPreserveReportOrder(t *testing.T) {
	reports := make([]GroupReconcileReport, 0, 29)
	for i := 0; i < 29; i++ {
		report := GroupReconcileReport{
			Group: db.ServerGroup{
				ID:   testPGUUID(byte(i + 1)),
				Name: fmt.Sprintf("group-%02d", i+1),
			},
			Error: fmt.Errorf("error-%02d", i+1),
		}
		if i == 1 || i == 17 {
			report.Error = nil
		}
		reports = append(reports, report)
	}

	details := buildGroupReconcileErrorDetails(reports, maxReconcileErrorDetails)

	assert.Equal(t, 27, countGroupReconcileErrors(reports))
	require.Len(t, details, maxReconcileErrorDetails)
	assert.Equal(t, map[string]string{
		"group_id":   reports[0].Group.ID.String(),
		"group_name": "group-01",
		"error":      "error-01",
	}, details[0])
	assert.Equal(t, map[string]string{
		"group_id":   reports[2].Group.ID.String(),
		"group_name": "group-03",
		"error":      "error-03",
	}, details[1])
	assert.Equal(t, map[string]string{
		"group_id":   reports[26].Group.ID.String(),
		"group_name": "group-27",
		"error":      "error-27",
	}, details[len(details)-1])
	assert.Empty(t, buildGroupReconcileErrorDetails(reports, 0))
	assert.Empty(t, buildGroupReconcileErrorDetails([]GroupReconcileReport{
		{Group: db.ServerGroup{Name: "successful"}},
	}, maxReconcileErrorDetails))
}

func TestBuildGroupMetricsSummaryUsesOnlyServersWithPlayersForResourceAverages(t *testing.T) {
	tests := []struct {
		name    string
		servers []util.ServerWithMetrics
		want    groupMetricsSummary
	}{
		{
			name: "empty",
			want: groupMetricsSummary{},
		},
		{
			name: "zero and negative player servers still count as servers",
			servers: []util.ServerWithMetrics{
				serverWithReportingMetrics(10, 0, 80, 800),
				serverWithReportingMetrics(11, -1, 60, 600),
			},
			want: groupMetricsSummary{totalServers: 2},
		},
		{
			name: "populated metrics exclude zero player resource usage",
			servers: []util.ServerWithMetrics{
				serverWithReportingMetrics(12, 0, 100, 1000),
				serverWithReportingMetrics(13, 5, 20, 200),
				serverWithReportingMetrics(14, 10, 40, 400),
				serverWithReportingMetrics(15, -2, 90, 900),
			},
			want: groupMetricsSummary{
				totalServers: 4,
				totalPlayers: 15,
				avgCPU:       30,
				avgMemory:    300,
			},
		},
		{
			name: "stale metrics cannot contribute ghost players or resource usage",
			servers: []util.ServerWithMetrics{
				serverWithReportingMetrics(16, 5, 20, 200),
				serverWithStaleReportingMetrics(17, 100, 1000, 10000),
			},
			want: groupMetricsSummary{
				totalServers: 2,
				totalPlayers: 5,
				avgCPU:       20,
				avgMemory:    200,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, buildGroupMetricsSummary(test.servers))
		})
	}
}

func TestRecordNetworkReconciliationSummarySuppressesErroredGroupTelemetry(t *testing.T) {
	network := db.McNetwork{ID: testPGUUID(30), Name: "network"}
	populatedGroup := db.ServerGroup{ID: testPGUUID(31), Name: "populated"}
	erroredGroup := db.ServerGroup{ID: testPGUUID(32), Name: "errored"}
	emptyGroup := db.ServerGroup{ID: testPGUUID(33), Name: "empty"}
	zeroPlayerGroup := db.ServerGroup{ID: testPGUUID(34), Name: "zero-player"}
	servers := []util.ServerWithMetrics{
		serverWithReportingGroupMetrics(40, populatedGroup.ID, 0, 100, 1000),
		serverWithReportingGroupMetrics(41, populatedGroup.ID, 2, 20, 200),
		serverWithReportingGroupMetrics(42, populatedGroup.ID, 3, 40, 400),
		serverWithReportingGroupMetrics(43, erroredGroup.ID, 9, 90, 900),
		serverWithReportingGroupMetrics(44, zeroPlayerGroup.ID, 0, 70, 700),
	}
	info := util.NewNetworkInfo(
		network,
		servers,
		[]db.ServerGroup{populatedGroup, erroredGroup, emptyGroup, zeroPlayerGroup},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	recorder := &recordingGroupMetricsTelemetry{}
	executor := &Executor{telemetry: recorder}
	ctx := context.WithValue(context.Background(), reportingContextKey{}, "suppression-sentinel")
	report := NetworkReconcileReport{
		Groups: []GroupReconcileReport{
			{Group: populatedGroup, ScalingMode: "SLOTS"},
			{Group: erroredGroup, ScalingMode: "SERVERS", Error: errors.New("invalid config")},
			{Group: emptyGroup, ScalingMode: "SERVERS"},
			{Group: zeroPlayerGroup, ScalingMode: "SLOTS"},
		},
		PersistentServerCount: 2,
	}

	executor.recordNetworkReconciliationSummary(ctx, info, report)

	assert.Equal(t, []recordedGroupMetrics{
		{
			groupID:      uuid.UUID(populatedGroup.ID.Bytes),
			networkID:    uuid.UUID(network.ID.Bytes),
			groupName:    "populated",
			networkName:  "network",
			scalingMode:  "SLOTS",
			totalServers: 3,
			totalPlayers: 5,
			avgCPU:       30,
			avgMemory:    300,
		},
		{
			groupID:      uuid.UUID(emptyGroup.ID.Bytes),
			networkID:    uuid.UUID(network.ID.Bytes),
			groupName:    "empty",
			networkName:  "network",
			scalingMode:  "SERVERS",
			totalServers: 0,
			totalPlayers: 0,
			avgCPU:       0,
			avgMemory:    0,
		},
		{
			groupID:      uuid.UUID(zeroPlayerGroup.ID.Bytes),
			networkID:    uuid.UUID(network.ID.Bytes),
			groupName:    "zero-player",
			networkName:  "network",
			scalingMode:  "SLOTS",
			totalServers: 1,
			totalPlayers: 0,
			avgCPU:       0,
			avgMemory:    0,
		},
	}, recorder.records)
	assertTelemetryContexts(t, recorder, 3, "suppression-sentinel")
}

func TestRecordNetworkReconciliationSummaryAddsUnderCapErrorDetails(t *testing.T) {
	network := db.McNetwork{ID: testPGUUID(90), Name: "network"}
	beforeGroup := db.ServerGroup{ID: testPGUUID(91), Name: "before"}
	errorGroup := db.ServerGroup{ID: testPGUUID(92), Name: "errored"}
	afterGroup := db.ServerGroup{ID: testPGUUID(93), Name: "after"}
	info := util.NewNetworkInfo(
		network,
		nil,
		[]db.ServerGroup{beforeGroup, errorGroup, afterGroup},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	event := wideevent.New("reconcile-test")
	ctx := wideevent.WithEvent(context.Background(), event)
	executor := &Executor{telemetry: &recordingGroupMetricsTelemetry{}}

	executor.recordNetworkReconciliationSummary(ctx, info, NetworkReconcileReport{
		Groups: []GroupReconcileReport{
			{Group: beforeGroup, ScalingMode: "SERVERS"},
			{Group: errorGroup, Error: errors.New("invalid scaling config")},
			{Group: afterGroup, ScalingMode: "SLOTS"},
		},
		PersistentServerCount: 2,
	})

	fields := wideEventMap(t, event)
	assert.Equal(t, int64(3), fields["group_count"])
	assert.Equal(t, int64(1), fields["group_reconcile_errors"])
	assert.Equal(t, int64(2), fields["persistent_server_count"])
	assert.Equal(t, int64(maxReconcileErrorDetails), fields["group_error_details_capped"])
	details, ok := fields["group_reconcile_error_details"].([]map[string]string)
	require.True(t, ok, "unexpected details type %T", fields["group_reconcile_error_details"])
	assert.Equal(t, []map[string]string{{
		"group_id":   errorGroup.ID.String(),
		"group_name": errorGroup.Name,
		"error":      "invalid scaling config",
	}}, details)
}

func TestRecordNetworkReconciliationSummaryOmitsErrorDetailsWhenAllGroupsSucceed(t *testing.T) {
	network := db.McNetwork{ID: testPGUUID(100), Name: "network"}
	group := db.ServerGroup{ID: testPGUUID(101), Name: "successful"}
	info := util.NewNetworkInfo(
		network,
		nil,
		[]db.ServerGroup{group},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	event := wideevent.New("reconcile-test")
	sentinelCtx := context.WithValue(
		context.Background(),
		reportingContextKey{},
		"success-sentinel",
	)
	ctx := wideevent.WithEvent(sentinelCtx, event)
	recorder := &recordingGroupMetricsTelemetry{}
	executor := &Executor{telemetry: recorder}

	executor.recordNetworkReconciliationSummary(ctx, info, NetworkReconcileReport{
		Groups: []GroupReconcileReport{{Group: group, ScalingMode: "SERVERS"}},
	})

	fields := wideEventMap(t, event)
	assert.Equal(t, int64(1), fields["group_count"])
	assert.Equal(t, int64(0), fields["group_reconcile_errors"])
	assert.Equal(t, int64(0), fields["persistent_server_count"])
	assert.NotContains(t, fields, "group_error_details_capped")
	assert.NotContains(t, fields, "group_reconcile_error_details")
	assertTelemetryContexts(t, recorder, 1, "success-sentinel")
}

type recordedGroupMetrics struct {
	groupID      uuid.UUID
	networkID    uuid.UUID
	groupName    string
	networkName  string
	scalingMode  string
	totalServers int
	totalPlayers int64
	avgCPU       float64
	avgMemory    float64
}

type recordingGroupMetricsTelemetry struct {
	telemetry.Telemetry
	contexts []context.Context
	records  []recordedGroupMetrics
}

func (r *recordingGroupMetricsTelemetry) RecordGroupMetrics(
	ctx context.Context,
	groupID uuid.UUID,
	networkID uuid.UUID,
	groupName string,
	networkName string,
	scalingMode string,
	totalServers int,
	totalPlayers int64,
	avgCPU float64,
	avgMemory float64,
) {
	r.contexts = append(r.contexts, ctx)
	r.records = append(r.records, recordedGroupMetrics{
		groupID:      groupID,
		networkID:    networkID,
		groupName:    groupName,
		networkName:  networkName,
		scalingMode:  scalingMode,
		totalServers: totalServers,
		totalPlayers: totalPlayers,
		avgCPU:       avgCPU,
		avgMemory:    avgMemory,
	})
}

type reportingContextKey struct{}

func assertTelemetryContexts(
	t *testing.T,
	recorder *recordingGroupMetricsTelemetry,
	wantCount int,
	wantValue string,
) {
	t.Helper()
	require.Len(t, recorder.contexts, wantCount)
	for _, receivedCtx := range recorder.contexts {
		assert.Equal(t, wantValue, receivedCtx.Value(reportingContextKey{}))
	}
}

func serverWithReportingMetrics(
	id byte,
	players int64,
	cpu float64,
	memory float64,
) util.ServerWithMetrics {
	return util.ServerWithMetrics{
		Server: &db.Server{ID: testPGUUID(id)},
		Metrics: cache.ServerMetrics{
			PlayerCount: players,
			CPUUsage:    cpu,
			MemoryUsage: memory,
		},
		MetricsFresh: true,
	}
}

func serverWithStaleReportingMetrics(
	id byte,
	players int64,
	cpu float64,
	memory float64,
) util.ServerWithMetrics {
	server := serverWithReportingMetrics(id, players, cpu, memory)
	server.MetricsFresh = false
	return server
}

func serverWithReportingGroupMetrics(
	id byte,
	groupID pgtype.UUID,
	players int64,
	cpu float64,
	memory float64,
) util.ServerWithMetrics {
	server := serverWithReportingMetrics(id, players, cpu, memory)
	server.ServerGroupID = groupID
	return server
}

func wideEventMap(t *testing.T, event *wideevent.WideEvent) map[string]any {
	t.Helper()
	encoder := zapcore.NewMapObjectEncoder()
	for _, field := range event.ToFields() {
		field.AddTo(encoder)
	}
	return encoder.Fields
}
