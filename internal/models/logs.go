package models

import (
	"time"

	"github.com/google/uuid"
)

// LogEntry describes a single server log record.
type LogEntry struct {
	Timestamp            time.Time  `json:"timestamp"`
	Sequence             uint64     `json:"sequence"`
	TraceID              string     `json:"trace_id,omitempty"`
	ServerID             uuid.UUID  `json:"server_id"`
	ServerName           string     `json:"server_name"`
	ServerType           string     `json:"server_type"`
	NumericalID          int32      `json:"numerical_id"`
	ServerGroupID        *uuid.UUID `json:"server_group_id,omitempty"`
	ServerGroupName      string     `json:"server_group_name,omitempty"`
	PersistentServerID   *uuid.UUID `json:"persistent_server_id,omitempty"`
	PersistentServerName string     `json:"persistent_server_name,omitempty"`
	ServerhostID         *uuid.UUID `json:"serverhost_id,omitempty"`
	ServerhostName       string     `json:"serverhost_name,omitempty"`
	Tags                 []string   `json:"tags,omitempty"`
	Severity             string     `json:"severity"`
	Message              string     `json:"message"`
}

// LogsResponse contains a page of server log records.
type LogsResponse struct {
	Logs    []LogEntry `json:"logs"`
	Cursor  *string    `json:"cursor,omitempty"`
	HasMore bool       `json:"has_more"`
}

// LogQueryRequest defines filters and pagination for querying server logs.
type LogQueryRequest struct {
	ServerIDs           []uuid.UUID `json:"server_ids,omitempty"`
	ServerGroupIDs      []uuid.UUID `json:"server_group_ids,omitempty"`
	PersistentServerIDs []uuid.UUID `json:"persistent_server_ids,omitempty"`
	ServerhostIDs       []uuid.UUID `json:"serverhost_ids,omitempty"`
	Severities          []string    `json:"severities,omitempty"`
	Tags                []string    `json:"tags,omitempty"`
	Search              string      `json:"search,omitempty"`
	From                *time.Time  `json:"from,omitempty"`
	To                  *time.Time  `json:"to,omitempty"`
	Limit               int         `json:"limit,omitempty"`
	Cursor              *string     `json:"cursor,omitempty"`
	Order               string      `json:"order,omitempty"`
}
