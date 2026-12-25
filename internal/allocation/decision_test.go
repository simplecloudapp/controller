package allocation

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

func TestAllocationLogObjectShapes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		marshaler  zapcore.ObjectMarshaler
		wantFields map[string]any
	}{
		{
			name: "failed group decision",
			marshaler: Decision{
				ServerGroupID: "group-1", ServerGroupName: "Lobby", MaxMemory: 1024,
				FailureReason: ReasonNoCapacity,
				HostPreferences: []HostPreferenceInfo{{
					HostID: "host-2", HostName: "Host Two", Priority: 10,
				}},
				Priority: 7,
			},
			wantFields: map[string]any{
				"server_group_id":   "group-1",
				"server_group_name": "Lobby",
				"is_persistent":     false,
				"max_memory":        int32(1024),
				"success":           false,
				"failure_reason":    "no_capacity",
				"host_preferences": []any{map[string]any{
					"host_id": "host-2", "host_name": "Host Two", "priority": 10,
				}},
				"priority": 7,
			},
		},
		{
			name: "successful persistent decision",
			marshaler: Decision{
				PersistentServerID: "persistent-1", IsPersistent: true, MaxMemory: 512,
				Success: true, AssignedHostID: "host-1", AssignedHostName: "Host One", Priority: 3,
			},
			wantFields: map[string]any{
				"persistent_server_id": "persistent-1",
				"is_persistent":        true,
				"max_memory":           int32(512),
				"success":              true,
				"assigned_host_id":     "host-1",
				"assigned_host_name":   "Host One",
				"priority":             3,
			},
		},
		{
			name: "result excludes separately logged decisions",
			marshaler: Result{
				TotalCandidates: 3, AllocatedCount: 2, FailedCount: 1, AvailableHosts: 1,
				AvailableHostMemory: 4096, TotalRequestedMemory: 3072,
				Hosts:     []HostInfo{{HostID: "host-1", HostName: "Host One", MaxMemory: 8192, UsedMemory: 4096}},
				Decisions: []Decision{{Priority: 1}},
			},
			wantFields: map[string]any{
				"total_candidates":       3,
				"allocated_count":        2,
				"failed_count":           1,
				"available_hosts":        1,
				"available_host_memory":  int64(4096),
				"total_requested_memory": int64(3072),
				"hosts": []any{map[string]any{
					"host_id": "host-1", "host_name": "Host One",
					"max_memory": int32(8192), "used_memory": int32(4096),
				}},
			},
		},
		{
			name: "result reports omitted failures and the search limit",
			marshaler: Result{
				TotalCandidates: 150, FailedCount: 150,
				OmittedFailures: 50, RelocationSteps: MaxRelocationSteps, RelocationLimitReached: true,
			},
			wantFields: map[string]any{
				"total_candidates":         150,
				"allocated_count":          0,
				"failed_count":             150,
				"available_hosts":          0,
				"available_host_memory":    int64(0),
				"total_requested_memory":   int64(0),
				"omitted_failures":         50,
				"relocation_steps":         MaxRelocationSteps,
				"relocation_limit_reached": true,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.wantFields, marshalAllocationLogObject(t, tt.marshaler))
		})
	}
}

func TestAllocationMetadataArraysHaveDeterministicOrder(t *testing.T) {
	t.Parallel()

	t.Run("hosts sort by ID then name", func(t *testing.T) {
		t.Parallel()
		hosts := HostInfoArray{
			{HostID: "host-b", HostName: "Beta"},
			{HostID: "host-a", HostName: "Zulu"},
			{HostID: "host-a", HostName: "Alpha"},
		}
		original := append(HostInfoArray(nil), hosts...)
		encoder := zapcore.NewMapObjectEncoder()

		require.NoError(t, encoder.AddArray("hosts", hosts))
		assert.Equal(t, []any{
			map[string]any{"host_id": "host-a", "host_name": "Alpha", "max_memory": int32(0), "used_memory": int32(0)},
			map[string]any{"host_id": "host-a", "host_name": "Zulu", "max_memory": int32(0), "used_memory": int32(0)},
			map[string]any{"host_id": "host-b", "host_name": "Beta", "max_memory": int32(0), "used_memory": int32(0)},
		}, encoder.Fields["hosts"])
		assert.Equal(t, original, hosts, "logging must not reorder host snapshots")
	})

	t.Run("preferences sort by priority ID then name", func(t *testing.T) {
		t.Parallel()
		preferences := HostPreferenceInfoArray{
			{HostID: "host-b", HostName: "Beta", Priority: 5},
			{HostID: "host-a", HostName: "Zulu", Priority: 5},
			{HostID: "host-a", HostName: "Alpha", Priority: 5},
			{HostID: "host-z", HostName: "Top", Priority: 10},
		}
		original := append(HostPreferenceInfoArray(nil), preferences...)
		encoder := zapcore.NewMapObjectEncoder()

		require.NoError(t, encoder.AddArray("preferences", preferences))
		assert.Equal(t, []any{
			map[string]any{"host_id": "host-z", "host_name": "Top", "priority": 10},
			map[string]any{"host_id": "host-a", "host_name": "Alpha", "priority": 5},
			map[string]any{"host_id": "host-a", "host_name": "Zulu", "priority": 5},
			map[string]any{"host_id": "host-b", "host_name": "Beta", "priority": 5},
		}, encoder.Fields["preferences"])
		assert.Equal(t, original, preferences, "logging must not reorder host preferences")
	})
}

func TestDecisionArrayLogsByPriorityThenGroupWithoutReordering(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		earlier Decision
		later   Decision
	}{
		{name: "priority descending", earlier: Decision{Priority: 2}, later: Decision{Priority: 1}},
		{name: "group ID", earlier: Decision{ServerGroupID: "a"}, later: Decision{ServerGroupID: "b"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			input := DecisionArray{tt.later, tt.earlier}
			original := append(DecisionArray(nil), input...)
			encoder := zapcore.NewMapObjectEncoder()

			require.NoError(t, encoder.AddArray("decisions", input))
			assert.Equal(t, []any{
				marshalAllocationLogObject(t, tt.earlier),
				marshalAllocationLogObject(t, tt.later),
			}, encoder.Fields["decisions"])
			assert.Equal(t, original, input, "logging must not reorder allocation decisions")
		})
	}
}

func marshalAllocationLogObject(t *testing.T, marshaler zapcore.ObjectMarshaler) map[string]any {
	t.Helper()

	encoder := zapcore.NewMapObjectEncoder()
	require.NoError(t, marshaler.MarshalLogObject(encoder))
	return encoder.Fields
}
