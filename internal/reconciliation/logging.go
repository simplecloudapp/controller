package reconciliation

import (
	"sort"

	"go.uber.org/zap/zapcore"
)

// RegisteredServerInfo describes a server registered during the current reconciliation tick.
type RegisteredServerInfo struct {
	ServerID             string `json:"server_id"`
	GroupName            string `json:"group_name,omitempty"`
	PersistentServerName string `json:"persistent_server_name,omitempty"`
	NumericalID          int32  `json:"numerical_id"`
}

// MarshalLogObject implements zapcore.ObjectMarshaler.
func (r RegisteredServerInfo) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("server_id", r.ServerID)
	if r.GroupName != "" {
		enc.AddString("group_name", r.GroupName)
	}
	if r.PersistentServerName != "" {
		enc.AddString("persistent_server_name", r.PersistentServerName)
	}
	enc.AddInt32("numerical_id", r.NumericalID)
	return nil
}

// RegisteredServerInfoArray marshals registered server information as a stable log array.
type RegisteredServerInfoArray []RegisteredServerInfo

// MarshalLogArray implements zapcore.ArrayMarshaler.
func (a RegisteredServerInfoArray) MarshalLogArray(enc zapcore.ArrayEncoder) error {
	for _, item := range sortedRegisteredServerInfos(a) {
		if err := enc.AppendObject(item); err != nil {
			return err
		}
	}
	return nil
}

// StartRequestInfo describes a server start request emitted during reconciliation.
type StartRequestInfo struct {
	ServerID             string `json:"server_id"`
	GroupName            string `json:"group_name,omitempty"`
	PersistentServerName string `json:"persistent_server_name,omitempty"`
	NumericalID          int32  `json:"numerical_id"`
	RegisteredThisTick   bool   `json:"registered_this_tick"`
}

// MarshalLogObject implements zapcore.ObjectMarshaler.
func (s StartRequestInfo) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("server_id", s.ServerID)
	if s.GroupName != "" {
		enc.AddString("group_name", s.GroupName)
	}
	if s.PersistentServerName != "" {
		enc.AddString("persistent_server_name", s.PersistentServerName)
	}
	enc.AddInt32("numerical_id", s.NumericalID)
	enc.AddBool("registered_this_tick", s.RegisteredThisTick)
	return nil
}

// StartRequestInfoArray marshals start request information as a stable log array.
type StartRequestInfoArray []StartRequestInfo

// MarshalLogArray implements zapcore.ArrayMarshaler.
func (a StartRequestInfoArray) MarshalLogArray(enc zapcore.ArrayEncoder) error {
	for _, item := range sortedStartRequestInfos(a) {
		if err := enc.AppendObject(item); err != nil {
			return err
		}
	}
	return nil
}

func sortedRegisteredServerInfos(items []RegisteredServerInfo) []RegisteredServerInfo {
	sorted := make([]RegisteredServerInfo, len(items))
	copy(sorted, items)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].ServerID != sorted[j].ServerID {
			return sorted[i].ServerID < sorted[j].ServerID
		}
		return sorted[i].NumericalID < sorted[j].NumericalID
	})
	return sorted
}

func sortedStartRequestInfos(items []StartRequestInfo) []StartRequestInfo {
	sorted := make([]StartRequestInfo, len(items))
	copy(sorted, items)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].ServerID != sorted[j].ServerID {
			return sorted[i].ServerID < sorted[j].ServerID
		}
		if sorted[i].RegisteredThisTick != sorted[j].RegisteredThisTick {
			return !sorted[i].RegisteredThisTick && sorted[j].RegisteredThisTick
		}
		return sorted[i].NumericalID < sorted[j].NumericalID
	})
	return sorted
}
