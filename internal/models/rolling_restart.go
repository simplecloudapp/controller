package models

// RollingRestartRequest initiates a rolling restart for a server group
type RollingRestartRequest struct {
	ServerGroupID string `json:"server_group_id"`
}

// RollingRestartResponse is returned when a rolling restart is initiated
type RollingRestartResponse struct {
	GroupID string `json:"group_id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// RollingRestartStatusResponse is returned for status queries
type RollingRestartStatusResponse struct {
	GroupID   string `json:"group_id"`
	Active    bool   `json:"active"`
	Timestamp string `json:"timestamp,omitempty"`
}

// CancelRollingRestartResponse is returned when a rolling restart is cancelled
type CancelRollingRestartResponse struct {
	GroupID string `json:"group_id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}
