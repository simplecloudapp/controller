// Package config defines server configuration value types.
package config

// ScalingMode identifies the metric used to scale a server group.
type ScalingMode string

const (
	// ScalingModeSlots scales according to available player slots.
	ScalingModeSlots ScalingMode = "SLOTS"
	// ScalingModeServers scales according to the number of server instances.
	ScalingModeServers ScalingMode = "SERVERS"
)

// IsValid reports whether the scaling mode is supported.
func (m ScalingMode) IsValid() bool {
	switch m {
	case ScalingModeSlots, ScalingModeServers:
		return true
	default:
		return false
	}
}
