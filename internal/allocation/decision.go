package allocation

import (
	"sort"

	"go.uber.org/zap/zapcore"
)

// HostInfo captures serverhost state at allocation time.
type HostInfo struct {
	HostID     string `json:"host_id"`
	HostName   string `json:"host_name"`
	MaxMemory  int32  `json:"max_memory"`
	UsedMemory int32  `json:"used_memory"`
}

// MarshalLogObject implements zapcore.ObjectMarshaler for structured logging.
func (h HostInfo) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("host_id", h.HostID)
	enc.AddString("host_name", h.HostName)
	enc.AddInt32("max_memory", h.MaxMemory)
	enc.AddInt32("used_memory", h.UsedMemory)
	return nil
}

// HostInfoArray wraps a slice of HostInfo for zap array logging.
type HostInfoArray []HostInfo

// MarshalLogArray implements zapcore.ArrayMarshaler.
func (a HostInfoArray) MarshalLogArray(enc zapcore.ArrayEncoder) error {
	for _, h := range sortedHostInfos(a) {
		if err := enc.AppendObject(h); err != nil {
			return err
		}
	}
	return nil
}

// HostPreferenceInfo captures a candidate's host preference for logging.
type HostPreferenceInfo struct {
	HostID   string `json:"host_id"`
	HostName string `json:"host_name"`
	Priority int    `json:"priority"`
}

// MarshalLogObject implements zapcore.ObjectMarshaler for structured logging.
func (h HostPreferenceInfo) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("host_id", h.HostID)
	enc.AddString("host_name", h.HostName)
	enc.AddInt("priority", h.Priority)
	return nil
}

// HostPreferenceInfoArray wraps a slice of HostPreferenceInfo for zap array logging.
type HostPreferenceInfoArray []HostPreferenceInfo

// MarshalLogArray implements zapcore.ArrayMarshaler.
func (a HostPreferenceInfoArray) MarshalLogArray(enc zapcore.ArrayEncoder) error {
	for _, h := range sortedHostPreferenceInfos(a) {
		if err := enc.AppendObject(h); err != nil {
			return err
		}
	}
	return nil
}

// Reason represents why a specific allocation decision was made.
type Reason string

const (
	// ReasonNoCapacity indicates that no host has enough memory for a candidate.
	ReasonNoCapacity Reason = "no_capacity"
	// ReasonConcurrentStartLimit indicates that viable hosts reached their start limits.
	ReasonConcurrentStartLimit Reason = "concurrent_start_limit"
	// ReasonNoViableHosts indicates that none of a candidate's preferred hosts are viable.
	ReasonNoViableHosts Reason = "no_viable_hosts"
	// ReasonNoActiveHosts indicates that the network has no active server hosts.
	ReasonNoActiveHosts Reason = "no_active_hosts"
)

// Decision tracks the outcome for a single server allocation attempt.
type Decision struct {
	ServerGroupID      string               `json:"server_group_id,omitempty"`
	ServerGroupName    string               `json:"server_group_name,omitempty"`
	PersistentServerID string               `json:"persistent_server_id,omitempty"`
	IsPersistent       bool                 `json:"is_persistent"`
	MaxMemory          int32                `json:"max_memory"`
	Success            bool                 `json:"success"`
	FailureReason      Reason               `json:"failure_reason,omitempty"`
	AssignedHostID     string               `json:"assigned_host_id,omitempty"`
	AssignedHostName   string               `json:"assigned_host_name,omitempty"`
	HostPreferences    []HostPreferenceInfo `json:"host_preferences,omitempty"`
	Priority           int                  `json:"priority"`
}

// MarshalLogObject implements zapcore.ObjectMarshaler for structured logging.
func (d Decision) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	if d.ServerGroupID != "" {
		enc.AddString("server_group_id", d.ServerGroupID)
	}
	if d.ServerGroupName != "" {
		enc.AddString("server_group_name", d.ServerGroupName)
	}
	if d.PersistentServerID != "" {
		enc.AddString("persistent_server_id", d.PersistentServerID)
	}
	enc.AddBool("is_persistent", d.IsPersistent)
	enc.AddInt32("max_memory", d.MaxMemory)
	enc.AddBool("success", d.Success)
	if d.FailureReason != "" {
		enc.AddString("failure_reason", string(d.FailureReason))
	}
	if d.AssignedHostID != "" {
		enc.AddString("assigned_host_id", d.AssignedHostID)
	}
	if d.AssignedHostName != "" {
		enc.AddString("assigned_host_name", d.AssignedHostName)
	}
	if len(d.HostPreferences) > 0 {
		_ = enc.AddArray("host_preferences", HostPreferenceInfoArray(d.HostPreferences))
	}
	enc.AddInt("priority", d.Priority)
	return nil
}

// Result collects all decisions from an allocation run.
type Result struct {
	TotalCandidates      int        `json:"total_candidates"`
	AllocatedCount       int        `json:"allocated_count"`
	FailedCount          int        `json:"failed_count"`
	AvailableHosts       int        `json:"available_hosts"`
	AvailableHostMemory  int64      `json:"available_host_memory"`
	TotalRequestedMemory int64      `json:"total_requested_memory"`
	Hosts                []HostInfo `json:"hosts,omitempty"`
	// Decisions holds every successful decision and the first MaxRecordedFailures failed ones.
	Decisions []Decision `json:"decisions,omitempty"`
	// OmittedFailures counts the failed candidates beyond MaxRecordedFailures, which have no
	// decision in Decisions.
	OmittedFailures int `json:"omitted_failures,omitempty"`
	// RelocationSteps counts the hosts the searches for room looked at, and
	// RelocationLimitReached reports whether they used up MaxRelocationSteps, after which the run
	// stopped searching.
	RelocationSteps        int  `json:"relocation_steps,omitempty"`
	RelocationLimitReached bool `json:"relocation_limit_reached,omitempty"`

	recordedFailures int
}

// MarshalLogObject implements zapcore.ObjectMarshaler for structured logging.
func (r Result) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddInt("total_candidates", r.TotalCandidates)
	enc.AddInt("allocated_count", r.AllocatedCount)
	enc.AddInt("failed_count", r.FailedCount)
	enc.AddInt("available_hosts", r.AvailableHosts)
	enc.AddInt64("available_host_memory", r.AvailableHostMemory)
	enc.AddInt64("total_requested_memory", r.TotalRequestedMemory)
	if r.OmittedFailures > 0 {
		enc.AddInt("omitted_failures", r.OmittedFailures)
	}
	if r.RelocationSteps > 0 {
		enc.AddInt("relocation_steps", r.RelocationSteps)
	}
	if r.RelocationLimitReached {
		enc.AddBool("relocation_limit_reached", true)
	}
	if len(r.Hosts) > 0 {
		_ = enc.AddArray("hosts", HostInfoArray(r.Hosts))
	}
	return nil
}

// DecisionArray wraps a slice of Decision for zap array logging.
type DecisionArray []Decision

// MarshalLogArray implements zapcore.ArrayMarshaler.
func (a DecisionArray) MarshalLogArray(enc zapcore.ArrayEncoder) error {
	for _, d := range sortedDecisions(a) {
		if err := enc.AppendObject(d); err != nil {
			return err
		}
	}
	return nil
}

func sortedHostInfos(items []HostInfo) []HostInfo {
	return sortedCopy(items, func(left, right HostInfo) bool {
		if left.HostID != right.HostID {
			return left.HostID < right.HostID
		}
		return left.HostName < right.HostName
	})
}

func sortedHostPreferenceInfos(items []HostPreferenceInfo) []HostPreferenceInfo {
	return sortedCopy(items, func(left, right HostPreferenceInfo) bool {
		if left.Priority != right.Priority {
			return left.Priority > right.Priority
		}
		if left.HostID != right.HostID {
			return left.HostID < right.HostID
		}
		return left.HostName < right.HostName
	})
}

func sortedDecisions(items []Decision) []Decision {
	return sortedCopy(items, func(left, right Decision) bool {
		if left.Priority != right.Priority {
			return left.Priority > right.Priority
		}
		if left.ServerGroupID != right.ServerGroupID {
			return left.ServerGroupID < right.ServerGroupID
		}
		if left.PersistentServerID != right.PersistentServerID {
			return left.PersistentServerID < right.PersistentServerID
		}
		if left.IsPersistent != right.IsPersistent {
			return !left.IsPersistent && right.IsPersistent
		}
		if left.MaxMemory != right.MaxMemory {
			return left.MaxMemory < right.MaxMemory
		}
		if left.Success != right.Success {
			return !left.Success && right.Success
		}
		if left.FailureReason != right.FailureReason {
			return left.FailureReason < right.FailureReason
		}
		if left.AssignedHostID != right.AssignedHostID {
			return left.AssignedHostID < right.AssignedHostID
		}
		if left.AssignedHostName != right.AssignedHostName {
			return left.AssignedHostName < right.AssignedHostName
		}
		return left.ServerGroupName < right.ServerGroupName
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
