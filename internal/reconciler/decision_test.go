package reconciler

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

func TestScaleUpDecisionLogsSlotContextWhenItHasSlots(t *testing.T) {
	t.Parallel()

	decision := ScaleUpDecision{
		ServersToStart: 1,
		Reason:         ReasonBelowMinAvailableSlots,
		AvailableSlots: 4,
		TargetSlots:    20,
	}
	encoder := zapcore.NewMapObjectEncoder()

	require.NoError(t, decision.MarshalLogObject(encoder))

	assert.Equal(t, map[string]any{
		"servers_to_start": 1,
		"reason":           "below_min_available_slots",
		"current_servers":  0,
		"min_servers":      0,
		"available_slots":  4,
		"target_slots":     20,
	}, encoder.Fields)
}

func TestGroupDecisionHasDecision(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		decision GroupDecision
		want     bool
	}{
		{name: "none", decision: GroupDecision{}, want: false},
		{name: "scale up", decision: GroupDecision{ScaleUp: &ScaleUpDecision{}}, want: true},
		{name: "scale down", decision: GroupDecision{ScaleDown: &ScaleDownDecision{}}, want: true},
		{
			name:     "rolling restart context without a scaling decision",
			decision: GroupDecision{RollingRestart: &RollingRestartInfo{}},
			want:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.decision.HasDecision())
		})
	}
}

func TestGroupDecisionLogShape(t *testing.T) {
	t.Parallel()

	restartTime := time.Date(2026, time.July, 31, 12, 30, 0, 0, time.UTC)
	decision := GroupDecision{
		GroupID:     "group-1",
		GroupName:   "lobby",
		ScalingMode: "SLOTS",
		ScaleUp: &ScaleUpDecision{
			ServersToStart: 1,
			Reason:         ReasonBelowMinAvailableSlots,
		},
		ScaleDown: &ScaleDownDecision{
			ServerID: "server-1",
			Reason:   ReasonRollingRestart,
		},
		RollingRestart: &RollingRestartInfo{Timestamp: restartTime, MaxConcurrent: 1},
	}

	encoder := zapcore.NewMapObjectEncoder()
	require.NoError(t, decision.MarshalLogObject(encoder))
	assert.Equal(t, map[string]any{
		"group_id":     "group-1",
		"group_name":   "lobby",
		"scaling_mode": "SLOTS",
		"scale_up": map[string]any{
			"servers_to_start": 1,
			"reason":           "below_min_available_slots",
			"current_servers":  0,
			"min_servers":      0,
		},
		"scale_down": map[string]any{
			"server_id": "server-1",
			"reason":    "rolling_restart",
		},
		"rolling_restart": map[string]any{
			"timestamp":             restartTime,
			"max_concurrent":        1,
			"new_servers_started":   0,
			"old_servers_remaining": 0,
		},
	}, encoder.Fields)
}

func TestDecisionArraysHaveDeterministicLogOrder(t *testing.T) {
	t.Parallel()

	t.Run("groups sort by ID then name", func(t *testing.T) {
		t.Parallel()

		decisions := GroupDecisionArray{
			{GroupID: "group-b", GroupName: "lobby", ScalingMode: "SERVERS"},
			{GroupID: "group-a", GroupName: "proxy", ScalingMode: "SLOTS"},
			{GroupID: "group-a", GroupName: "lobby", ScalingMode: "SERVERS"},
		}
		original := append(GroupDecisionArray(nil), decisions...)
		encoder := zapcore.NewMapObjectEncoder()

		require.NoError(t, encoder.AddArray("decisions", decisions))
		assert.Equal(t, []any{
			map[string]any{"group_id": "group-a", "group_name": "lobby", "scaling_mode": "SERVERS"},
			map[string]any{"group_id": "group-a", "group_name": "proxy", "scaling_mode": "SLOTS"},
			map[string]any{"group_id": "group-b", "group_name": "lobby", "scaling_mode": "SERVERS"},
		}, encoder.Fields["decisions"])
		assert.Equal(t, original, decisions, "logging must not reorder the reconciliation result")
	})

	t.Run("persistent decisions sort by ID action then reason", func(t *testing.T) {
		t.Parallel()

		decisions := PersistentDecisionArray{
			{PersistentServerID: "server-b", Action: "start", Reason: ReasonPersistentNotRunning},
			{PersistentServerID: "server-a", Action: "stop", Reason: ReasonPersistentInactive},
			{PersistentServerID: "server-a", Action: "start", Reason: ReasonPersistentNotRunning},
			{PersistentServerID: "server-a", Action: "start", Reason: ReasonBelowMinServers},
		}
		original := append(PersistentDecisionArray(nil), decisions...)
		encoder := zapcore.NewMapObjectEncoder()

		require.NoError(t, encoder.AddArray("decisions", decisions))
		got := encoder.Fields["decisions"].([]any)
		assert.Equal(t, []any{
			map[string]any{"persistent_server_id": "server-a", "persistent_server_name": "", "action": "start", "reason": "below_min_servers"},
			map[string]any{"persistent_server_id": "server-a", "persistent_server_name": "", "action": "start", "reason": "persistent_not_running"},
			map[string]any{"persistent_server_id": "server-a", "persistent_server_name": "", "action": "stop", "reason": "persistent_inactive"},
			map[string]any{"persistent_server_id": "server-b", "persistent_server_name": "", "action": "start", "reason": "persistent_not_running"},
		}, got)
		assert.Equal(t, original, decisions, "logging must not reorder the reconciliation result")
	})
}
