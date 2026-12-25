package reconciler

import (
	"testing"

	"controller-v2/internal/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReconcileScalingModeString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		mode ReconcileScalingMode
		want string
	}{
		{name: "slots", mode: ReconcileScalingModeSlots, want: "SLOTS"},
		{name: "servers", mode: ReconcileScalingModeServers, want: "SERVERS"},
		{name: "unknown", mode: ReconcileScalingMode(99), want: "UNKNOWN"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.mode.String())
		})
	}
}

func TestNewReconcileScalingConfig(t *testing.T) {
	t.Parallel()

	raw := models.ScalingConfig{
		MinServers:      2,
		MaxServers:      7,
		ScalingMode:     models.ScalingModeServers,
		AvailableSlots:  30,
		PlayerThreshold: 0.75,
		ScaleDown: models.ScaleDownConfig{
			IdleTime:      "10m",
			IgnorePlayers: true,
		},
	}

	got, err := NewReconcileScalingConfig(raw)
	require.NoError(t, err)
	assert.Equal(t, ReconcileScalingConfig{
		MinServers:      2,
		MaxServers:      7,
		Mode:            ReconcileScalingModeServers,
		AvailableSlots:  30,
		PlayerThreshold: 0.75,
		ScaleDown: ReconcileScaleDownConfig{
			IdleTime:      "10m",
			IgnorePlayers: true,
		},
	}, got)
}

func TestNewReconcileScalingConfigRejectsUnknownMode(t *testing.T) {
	t.Parallel()

	got, err := NewReconcileScalingConfig(models.ScalingConfig{ScalingMode: "LOAD"})

	assert.Zero(t, got)
	assert.EqualError(t, err, "invalid scaling mode: LOAD")
}

func TestNewReconcileScalingConfigClampsAbsurdCounts(t *testing.T) {
	t.Parallel()

	got, err := NewReconcileScalingConfig(models.ScalingConfig{
		MinServers:     1_000_000_000_000_000,
		MaxServers:     1_000_000_000_000_000,
		ScalingMode:    models.ScalingModeSlots,
		AvailableSlots: 1_000_000_000_000_000,
	})

	require.NoError(t, err)
	assert.Equal(t, models.MaxServerGroupServers, got.MinServers)
	assert.Equal(t, models.MaxServerGroupServers, got.MaxServers)
	assert.Equal(t, models.MaxServerGroupAvailableSlots, got.AvailableSlots)
}
