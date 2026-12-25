package clickhouse

import (
	"time"

	"github.com/google/uuid"
)

// LogEntry describes one server log record.
type LogEntry struct {
	NetworkID            uuid.UUID
	NetworkName          string
	ServerID             uuid.UUID
	ServerGroupID        *uuid.UUID
	ServerGroupName      string
	PersistentServerID   *uuid.UUID
	PersistentServerName string
	ServerName           string
	ServerType           string
	NumericalID          int32
	Tags                 []string
	ServerhostID         *uuid.UUID
	ServerhostName       string
	Timestamp            time.Time
	Sequence             uint64
	TraceID              string
	Severity             string
	Message              string
}

// LogCursor identifies a stable position in an ordered log query.
type LogCursor struct {
	Timestamp time.Time
	Sequence  uint64
	ServerID  uuid.UUID
}

// LogQueryParams defines the filters, order, and page size for a log query.
type LogQueryParams struct {
	NetworkID           uuid.UUID
	ServerIDs           []uuid.UUID
	ServerGroupIDs      []uuid.UUID
	PersistentServerIDs []uuid.UUID
	ServerhostIDs       []uuid.UUID
	Severities          []string
	Tags                []string
	Search              string
	From                *time.Time
	To                  *time.Time
	Limit               int
	Cursor              *LogCursor
	Order               string
}

// LogQueryResult contains one page of logs and its continuation state.
type LogQueryResult struct {
	Logs    []LogEntry
	Cursor  *LogCursor
	HasMore bool
}
