package allocation

import (
	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

// ServerCreateFunc creates a server representation for an allocation workflow.
type ServerCreateFunc func() (interface{}, error)

// HostPreference ranks a server host as a destination for a start candidate.
type HostPreference struct {
	HostID   string
	Priority int
}

// ServerStartCandidate describes a pending server start and its host preferences.
type ServerStartCandidate struct {
	Priority         int
	IsPersistent     bool
	Group            *db.ServerGroup
	PersistentServer *db.PersistentServer
	MaxMemory        int32
	HostPreferences  []HostPreference

	// ManualStartID is set when the candidate fulfils a manual start request, so the caller can
	// tell which requests got a server. Allocation itself ignores it.
	ManualStartID pgtype.UUID
}
