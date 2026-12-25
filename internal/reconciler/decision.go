// Package reconciler computes server start and stop plans from network state.
package reconciler

import (
	"sort"
	"time"

	"go.uber.org/zap/zapcore"
)

// DecisionReason represents why a scaling decision was made.
type DecisionReason string

const (
	// ReasonBelowMinServers indicates that the effective server count is below its configured minimum.
	ReasonBelowMinServers DecisionReason = "below_min_servers"
	// ReasonBelowMinAvailableSlots indicates that available player capacity is below its configured target.
	ReasonBelowMinAvailableSlots DecisionReason = "below_min_available_slots"

	// ReasonServerIdleTimeout indicates that an idle server has exceeded its configured lifetime.
	ReasonServerIdleTimeout DecisionReason = "server_idle_timeout"
	// ReasonRollingRestart indicates that a server should be replaced during a rolling restart.
	ReasonRollingRestart DecisionReason = "rolling_restart"

	// ReasonGroupInactive indicates that a server belongs to an inactive group.
	ReasonGroupInactive DecisionReason = "group_inactive"

	// ReasonPersistentNotRunning indicates that an active persistent server has no running instance.
	ReasonPersistentNotRunning DecisionReason = "persistent_not_running"
	// ReasonPersistentInactive indicates that an inactive persistent server still has a running instance.
	ReasonPersistentInactive DecisionReason = "persistent_inactive"
)

// ScaleUpDecision captures the decision to start servers.
type ScaleUpDecision struct {
	ServersToStart int            `json:"servers_to_start"`
	Reason         DecisionReason `json:"reason"`
	CurrentServers int            `json:"current_servers"`
	MinServers     int            `json:"min_servers"`
	AvailableSlots int            `json:"available_slots,omitempty"`
	TargetSlots    int            `json:"target_slots,omitempty"`
}

// MarshalLogObject implements zapcore.ObjectMarshaler for structured logging.
func (d ScaleUpDecision) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddInt("servers_to_start", d.ServersToStart)
	enc.AddString("reason", string(d.Reason))
	enc.AddInt("current_servers", d.CurrentServers)
	enc.AddInt("min_servers", d.MinServers)
	if d.AvailableSlots > 0 || d.TargetSlots > 0 {
		enc.AddInt("available_slots", d.AvailableSlots)
		enc.AddInt("target_slots", d.TargetSlots)
	}
	return nil
}

// ScaleDownDecision captures the decision to stop a server.
type ScaleDownDecision struct {
	ServerID string         `json:"server_id"`
	Reason   DecisionReason `json:"reason"`
}

// MarshalLogObject implements zapcore.ObjectMarshaler for structured logging.
func (d ScaleDownDecision) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("server_id", d.ServerID)
	enc.AddString("reason", string(d.Reason))
	return nil
}

// GroupDecision captures both decisions for a group (either can be nil).
type GroupDecision struct {
	GroupID     string `json:"group_id"`
	GroupName   string `json:"group_name"`
	ScalingMode string `json:"scaling_mode"`

	ScaleUp   *ScaleUpDecision   `json:"scale_up,omitempty"`
	ScaleDown *ScaleDownDecision `json:"scale_down,omitempty"`

	RollingRestart *RollingRestartInfo `json:"rolling_restart,omitempty"`
}

// HasDecision returns true if this GroupDecision has at least one decision.
func (d GroupDecision) HasDecision() bool {
	return d.ScaleUp != nil || d.ScaleDown != nil
}

// MarshalLogObject implements zapcore.ObjectMarshaler for structured logging.
func (d GroupDecision) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("group_id", d.GroupID)
	enc.AddString("group_name", d.GroupName)
	enc.AddString("scaling_mode", d.ScalingMode)

	if d.ScaleUp != nil {
		_ = enc.AddObject("scale_up", d.ScaleUp)
	}
	if d.ScaleDown != nil {
		_ = enc.AddObject("scale_down", d.ScaleDown)
	}
	if d.RollingRestart != nil {
		_ = enc.AddObject("rolling_restart", d.RollingRestart)
	}

	return nil
}

// PersistentDecision captures the decision made for a persistent server during reconciliation.
type PersistentDecision struct {
	PersistentServerID   string         `json:"persistent_server_id"`
	PersistentServerName string         `json:"persistent_server_name"`
	Action               string         `json:"action"` // "start" or "stop"
	Reason               DecisionReason `json:"reason"`
}

// MarshalLogObject implements zapcore.ObjectMarshaler for structured logging.
func (d PersistentDecision) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("persistent_server_id", d.PersistentServerID)
	enc.AddString("persistent_server_name", d.PersistentServerName)
	enc.AddString("action", d.Action)
	enc.AddString("reason", string(d.Reason))
	return nil
}

// RollingRestartInfo captures context about an ongoing rolling restart.
type RollingRestartInfo struct {
	Timestamp           time.Time `json:"timestamp"`
	MaxConcurrent       int       `json:"max_concurrent"`
	NewServersStarted   int       `json:"new_servers_started"`
	OldServersRemaining int       `json:"old_servers_remaining"`
}

// MarshalLogObject implements zapcore.ObjectMarshaler for structured logging.
func (r RollingRestartInfo) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddTime("timestamp", r.Timestamp)
	enc.AddInt("max_concurrent", r.MaxConcurrent)
	enc.AddInt("new_servers_started", r.NewServersStarted)
	enc.AddInt("old_servers_remaining", r.OldServersRemaining)
	return nil
}

// GroupDecisionArray wraps a slice of GroupDecision for zap array logging.
type GroupDecisionArray []GroupDecision

// MarshalLogArray implements zapcore.ArrayMarshaler.
func (a GroupDecisionArray) MarshalLogArray(enc zapcore.ArrayEncoder) error {
	for _, d := range sortedGroupDecisions(a) {
		if err := enc.AppendObject(d); err != nil {
			return err
		}
	}
	return nil
}

// PersistentDecisionArray wraps a slice of PersistentDecision for zap array logging.
type PersistentDecisionArray []PersistentDecision

// MarshalLogArray implements zapcore.ArrayMarshaler.
func (a PersistentDecisionArray) MarshalLogArray(enc zapcore.ArrayEncoder) error {
	for _, d := range sortedPersistentDecisions(a) {
		if err := enc.AppendObject(d); err != nil {
			return err
		}
	}
	return nil
}

func sortedGroupDecisions(items []GroupDecision) []GroupDecision {
	return sortedCopy(items, func(left, right GroupDecision) bool {
		if left.GroupID != right.GroupID {
			return left.GroupID < right.GroupID
		}
		return left.GroupName < right.GroupName
	})
}

func sortedPersistentDecisions(items []PersistentDecision) []PersistentDecision {
	return sortedCopy(items, func(left, right PersistentDecision) bool {
		if left.PersistentServerID != right.PersistentServerID {
			return left.PersistentServerID < right.PersistentServerID
		}
		if left.Action != right.Action {
			return left.Action < right.Action
		}
		return left.Reason < right.Reason
	})
}

func sortedCopy[T any](items []T, less func(left, right T) bool) []T {
	sorted := make([]T, len(items))
	copy(sorted, items)
	sort.SliceStable(sorted, func(i, j int) bool {
		return less(sorted[i], sorted[j])
	})
	return sorted
}
