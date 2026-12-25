package reconciler

import (
	"controller-v2/internal/models"
	"fmt"
)

// ReconcileScalingMode selects the capacity measure used when planning group scaling.
type ReconcileScalingMode int

const (
	// ReconcileScalingModeSlots scales a group according to available player slots.
	ReconcileScalingModeSlots ReconcileScalingMode = iota
	// ReconcileScalingModeServers scales a group according to its effective server count.
	ReconcileScalingModeServers
)

func (m ReconcileScalingMode) String() string {
	switch m {
	case ReconcileScalingModeSlots:
		return "SLOTS"
	case ReconcileScalingModeServers:
		return "SERVERS"
	default:
		return "UNKNOWN"
	}
}

// ReconcileScaleDownConfig controls when excess capacity may be removed.
type ReconcileScaleDownConfig struct {
	IdleTime      string
	IgnorePlayers bool
}

// ReconcileScalingConfig contains the validated scaling settings used by reconcilers.
type ReconcileScalingConfig struct {
	MinServers      int
	MaxServers      int
	Mode            ReconcileScalingMode
	AvailableSlots  int
	PlayerThreshold float64
	ScaleDown       ReconcileScaleDownConfig
}

// NewReconcileScalingConfig validates and converts a model scaling configuration.
// It clamps counts to the API limits in models, because the database does not
// enforce them: a group stored above a limit is reconciled as if it were at
// the limit, so a stored count such as 1e15 cannot make the leader allocate
// that many start candidates.
func NewReconcileScalingConfig(raw models.ScalingConfig) (ReconcileScalingConfig, error) {
	mode, err := reconcileScalingModeFromModel(raw.ScalingMode)
	if err != nil {
		return ReconcileScalingConfig{}, err
	}

	return ReconcileScalingConfig{
		MinServers:      min(raw.MinServers, models.MaxServerGroupServers),
		MaxServers:      min(raw.MaxServers, models.MaxServerGroupServers),
		Mode:            mode,
		AvailableSlots:  min(raw.AvailableSlots, models.MaxServerGroupAvailableSlots),
		PlayerThreshold: raw.PlayerThreshold,
		ScaleDown: ReconcileScaleDownConfig{
			IdleTime:      raw.ScaleDown.IdleTime,
			IgnorePlayers: raw.ScaleDown.IgnorePlayers,
		},
	}, nil
}

func reconcileScalingModeFromModel(mode models.ScalingMode) (ReconcileScalingMode, error) {
	switch mode {
	case models.ScalingModeSlots:
		return ReconcileScalingModeSlots, nil
	case models.ScalingModeServers:
		return ReconcileScalingModeServers, nil
	default:
		return 0, fmt.Errorf("invalid scaling mode: %s", mode)
	}
}
