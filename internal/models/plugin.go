package models

// CreatePluginRequest defines a plugin to create.
type CreatePluginRequest struct {
	Name        string `json:"name" binding:"required"`
	SourceType  string `json:"source_type" binding:"required"`
	SourceValue string `json:"source_value" binding:"required"`
}

// UpdatePluginRequest defines the mutable properties of a plugin.
type UpdatePluginRequest struct {
	Name        string `json:"name" binding:"required"`
	SourceType  string `json:"source_type" binding:"required"`
	SourceValue string `json:"source_value" binding:"required"`
}

// PluginResponse describes a plugin registered with a network.
type PluginResponse struct {
	ID          string `json:"id"`
	McNetworkID string `json:"mc_network_id"`
	Name        string `json:"name"`
	SourceType  string `json:"source_type"`
	SourceValue string `json:"source_value"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// ListPluginsResponse contains the plugins registered with a network.
type ListPluginsResponse struct {
	Plugins []PluginResponse `json:"plugins"`
	Count   int              `json:"count"`
}

// DeletePluginResponse confirms the deletion of a plugin.
type DeletePluginResponse struct {
	PluginID string `json:"plugin_id"`
	Name     string `json:"name"`
	Message  string `json:"message"`
}

// CreatePluginAssignmentRequest defines a plugin assignment to a server target.
type CreatePluginAssignmentRequest struct {
	PluginID           *string `json:"plugin_id,omitempty"`
	PluginName         *string `json:"plugin_name,omitempty"`
	SourceType         *string `json:"source_type,omitempty"`
	SourceValue        *string `json:"source_value,omitempty"`
	Version            *string `json:"version,omitempty"`
	Required           bool    `json:"required"`
	ServerGroupID      *string `json:"server_group_id,omitempty"`
	PersistentServerID *string `json:"persistent_server_id,omitempty"`
}

// UpdatePluginAssignmentRequest defines the mutable properties of a plugin assignment.
type UpdatePluginAssignmentRequest struct {
	PluginReferenceInput
}

// BulkCreatePluginAssignmentsRequest assigns plugins to multiple server targets.
type BulkCreatePluginAssignmentsRequest struct {
	Plugins             []PluginReferenceInput `json:"plugins"`
	ServerGroupIDs      []string               `json:"server_group_ids,omitempty"`
	PersistentServerIDs []string               `json:"persistent_server_ids,omitempty"`
}

// BulkCreatePluginAssignmentsResponse summarizes a bulk plugin assignment operation.
type BulkCreatePluginAssignmentsResponse struct {
	TargetCount              int    `json:"target_count"`
	CreatedPluginAssignments int    `json:"created_plugin_assignments"`
	SkippedPluginAssignments int    `json:"skipped_plugin_assignments"`
	Message                  string `json:"message"`
}

// PluginAssignmentResponse describes a plugin assigned to a server target.
type PluginAssignmentResponse struct {
	ID                 string  `json:"id"`
	McNetworkID        string  `json:"mc_network_id"`
	PluginID           string  `json:"plugin_id"`
	PluginName         string  `json:"plugin_name"`
	SourceType         string  `json:"source_type"`
	SourceValue        string  `json:"source_value"`
	Version            *string `json:"version,omitempty"`
	Required           bool    `json:"required"`
	ServerGroupID      *string `json:"server_group_id,omitempty"`
	PersistentServerID *string `json:"persistent_server_id,omitempty"`
	CreatedAt          string  `json:"created_at"`
	UpdatedAt          string  `json:"updated_at"`
}

// ListPluginAssignmentsResponse contains plugin assignments for a network.
type ListPluginAssignmentsResponse struct {
	PluginAssignments []PluginAssignmentResponse `json:"plugin_assignments"`
	Count             int                        `json:"count"`
}

// DeletePluginAssignmentResponse confirms the deletion of a plugin assignment.
type DeletePluginAssignmentResponse struct {
	AssignmentID string `json:"assignment_id"`
	Message      string `json:"message"`
}

// BulkDeletePluginAssignmentsRequest identifies plugin assignments to delete.
type BulkDeletePluginAssignmentsRequest struct {
	AssignmentIDs []string `json:"assignment_ids"`
}

// BulkDeletePluginAssignmentsResponse summarizes a bulk plugin assignment deletion.
type BulkDeletePluginAssignmentsResponse struct {
	DeletedCount int    `json:"deleted_count"`
	Message      string `json:"message"`
}
