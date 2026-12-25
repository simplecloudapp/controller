package models

// PluginReferenceInput identifies a plugin and its assignment options.
type PluginReferenceInput struct {
	PluginID    *string `json:"plugin_id,omitempty"`
	PluginName  *string `json:"plugin_name,omitempty"`
	SourceType  *string `json:"source_type,omitempty"`
	SourceValue *string `json:"source_value,omitempty"`
	Version     *string `json:"version,omitempty"`
	Required    bool    `json:"required"`
}

// CreatePluginCollectionRequest defines a plugin collection to create.
type CreatePluginCollectionRequest struct {
	Name string `json:"name"`
}

// UpdatePluginCollectionRequest defines the mutable properties of a plugin collection.
type UpdatePluginCollectionRequest struct {
	Name string `json:"name"`
}

// PluginCollectionResponse describes a plugin collection registered with a network.
type PluginCollectionResponse struct {
	ID          string `json:"id"`
	McNetworkID string `json:"mc_network_id"`
	Name        string `json:"name"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// ListPluginCollectionsResponse contains the plugin collections registered with a network.
type ListPluginCollectionsResponse struct {
	PluginCollections []PluginCollectionResponse `json:"plugin_collections"`
	Count             int                        `json:"count"`
}

// DeletePluginCollectionResponse confirms the deletion of a plugin collection.
type DeletePluginCollectionResponse struct {
	PluginCollectionID string `json:"plugin_collection_id"`
	Name               string `json:"name"`
	Message            string `json:"message"`
}

// CreatePluginCollectionPluginRequest adds a plugin to a collection.
type CreatePluginCollectionPluginRequest struct {
	PluginCollectionID string `json:"plugin_collection_id"`
	PluginReferenceInput
}

// PluginCollectionPluginResponse describes a plugin included in a collection.
type PluginCollectionPluginResponse struct {
	ID                 string  `json:"id"`
	McNetworkID        string  `json:"mc_network_id"`
	PluginCollectionID string  `json:"plugin_collection_id"`
	PluginID           string  `json:"plugin_id"`
	PluginName         string  `json:"plugin_name"`
	SourceType         string  `json:"source_type"`
	SourceValue        string  `json:"source_value"`
	Version            *string `json:"version,omitempty"`
	Required           bool    `json:"required"`
	CreatedAt          string  `json:"created_at"`
	UpdatedAt          string  `json:"updated_at"`
}

// ListPluginCollectionPluginsResponse contains the plugins included in a collection.
type ListPluginCollectionPluginsResponse struct {
	PluginCollectionPlugins []PluginCollectionPluginResponse `json:"plugin_collection_plugins"`
	Count                   int                              `json:"count"`
}

// DeletePluginCollectionPluginResponse confirms the removal of a plugin from a collection.
type DeletePluginCollectionPluginResponse struct {
	PluginCollectionPluginID string `json:"plugin_collection_plugin_id"`
	Message                  string `json:"message"`
}

// CreatePluginCollectionAssignmentRequest assigns a plugin collection to a server target.
type CreatePluginCollectionAssignmentRequest struct {
	PluginCollectionID string  `json:"plugin_collection_id"`
	ServerGroupID      *string `json:"server_group_id,omitempty"`
	PersistentServerID *string `json:"persistent_server_id,omitempty"`
}

// BulkCreatePluginCollectionAssignmentsRequest assigns a collection to multiple server targets.
type BulkCreatePluginCollectionAssignmentsRequest struct {
	PluginCollectionID  string   `json:"plugin_collection_id"`
	ServerGroupIDs      []string `json:"server_group_ids,omitempty"`
	PersistentServerIDs []string `json:"persistent_server_ids,omitempty"`
}

// BulkCreatePluginCollectionAssignmentsResponse summarizes a bulk collection assignment operation.
type BulkCreatePluginCollectionAssignmentsResponse struct {
	PluginCollectionID           string `json:"plugin_collection_id"`
	TargetCount                  int    `json:"target_count"`
	CreatedCollectionAssignments int    `json:"created_collection_assignments"`
	SkippedCollectionAssignments int    `json:"skipped_collection_assignments"`
	CreatedPluginAssignments     int    `json:"created_plugin_assignments"`
	SkippedPluginAssignments     int    `json:"skipped_plugin_assignments"`
	Message                      string `json:"message"`
}

// ReapplyPluginCollectionAssignmentsRequest selects collection assignments to reapply.
type ReapplyPluginCollectionAssignmentsRequest struct {
	PluginCollectionID  *string  `json:"plugin_collection_id,omitempty"`
	ServerGroupIDs      []string `json:"server_group_ids,omitempty"`
	PersistentServerIDs []string `json:"persistent_server_ids,omitempty"`
}

// ReapplyPluginCollectionAssignmentsResponse summarizes a collection reapplication operation.
type ReapplyPluginCollectionAssignmentsResponse struct {
	ReappliedCollectionAssignments int    `json:"reapplied_collection_assignments"`
	CreatedPluginAssignments       int    `json:"created_plugin_assignments"`
	SkippedPluginAssignments       int    `json:"skipped_plugin_assignments"`
	Message                        string `json:"message"`
}

// PluginCollectionAssignmentResponse describes a collection assigned to a server target.
type PluginCollectionAssignmentResponse struct {
	ID                   string  `json:"id"`
	McNetworkID          string  `json:"mc_network_id"`
	PluginCollectionID   string  `json:"plugin_collection_id"`
	PluginCollectionName string  `json:"plugin_collection_name"`
	ServerGroupID        *string `json:"server_group_id,omitempty"`
	PersistentServerID   *string `json:"persistent_server_id,omitempty"`
	CreatedAt            string  `json:"created_at"`
	UpdatedAt            string  `json:"updated_at"`
}

// CreatePluginCollectionAssignmentResponse describes a newly created collection assignment.
type CreatePluginCollectionAssignmentResponse struct {
	PluginCollectionAssignmentResponse
	CreatedPluginAssignments int `json:"created_plugin_assignments"`
	SkippedPluginAssignments int `json:"skipped_plugin_assignments"`
}

// ListPluginCollectionAssignmentsResponse contains collection assignments for a network.
type ListPluginCollectionAssignmentsResponse struct {
	PluginCollectionAssignments []PluginCollectionAssignmentResponse `json:"plugin_collection_assignments"`
	Count                       int                                  `json:"count"`
}

// DeletePluginCollectionAssignmentResponse confirms the deletion of a collection assignment.
type DeletePluginCollectionAssignmentResponse struct {
	AssignmentID string `json:"assignment_id"`
	Message      string `json:"message"`
}
