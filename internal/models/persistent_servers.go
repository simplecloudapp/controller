package models

// CreatePersistentServerRequest represents the request to create a new persistent server
// @Description Request to create a new persistent server
type CreatePersistentServerRequest struct {
	Name                string                 `json:"name" example:"my-persistent-server"`
	Type                string                 `json:"type" example:"SERVER" enums:"SERVER,PROXY"`
	MinMemory           int                    `json:"min_memory" example:"1024"`
	MaxMemory           int                    `json:"max_memory" example:"2048"`
	MaxPlayers          int                    `json:"max_players" example:"50"`
	Priority            int                    `json:"priority" example:"10"`
	Tags                []string               `json:"tags"`
	Properties          map[string]interface{} `json:"properties"`
	ServerhostID        *string                `json:"serverhost_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	Workflows           WorkflowsConfig        `json:"workflows"`
	Source              SourceConfig           `json:"source"`
	Plugins             []PluginReferenceInput `json:"plugins,omitempty"`
	PluginCollectionIDs []string               `json:"plugin_collection_ids,omitempty"`
	Active              bool                   `json:"active" example:"true"`
}

// UpdatePersistentServerRequest represents the request to update an existing persistent server
// @Description Request to update an existing persistent server
type UpdatePersistentServerRequest struct {
	Name         string                 `json:"name" example:"my-persistent-server"`
	Type         string                 `json:"type" example:"SERVER" enums:"SERVER,PROXY"`
	MinMemory    int                    `json:"min_memory" example:"1024"`
	MaxMemory    int                    `json:"max_memory" example:"2048"`
	MaxPlayers   int                    `json:"max_players" example:"50"`
	Priority     int                    `json:"priority" example:"10"`
	Tags         []string               `json:"tags"`
	Properties   map[string]interface{} `json:"properties"`
	ServerhostID *string                `json:"serverhost_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	Workflows    WorkflowsConfig        `json:"workflows"`
	Source       SourceConfig           `json:"source"`
	Active       bool                   `json:"active" example:"true"`
}

// PatchPersistentServerRequest represents the request to partially update an existing persistent server
// @Description Request to partially update an existing persistent server
type PatchPersistentServerRequest struct {
	Name         *string                `json:"name,omitempty" example:"my-persistent-server"`
	Type         *string                `json:"type,omitempty" example:"SERVER" enums:"SERVER,PROXY"`
	MinMemory    *int                   `json:"min_memory,omitempty" example:"1024"`
	MaxMemory    *int                   `json:"max_memory,omitempty" example:"2048"`
	MaxPlayers   *int                   `json:"max_players,omitempty" example:"50"`
	Priority     *int                   `json:"priority,omitempty" example:"10"`
	Tags         []string               `json:"tags,omitempty"`
	Properties   map[string]interface{} `json:"properties,omitempty"`
	ServerhostID *string                `json:"serverhost_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	Workflows    *WorkflowsConfig       `json:"workflows,omitempty"`
	Source       *SourceConfig          `json:"source,omitempty"`
	Active       *bool                  `json:"active,omitempty" example:"true"`
}

// CreatePersistentServerResponse represents the response for creating a new persistent server
// @Description Response for creating a new persistent server
type CreatePersistentServerResponse struct {
	PersistentServerID string                 `json:"persistent_server_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name               string                 `json:"name" example:"my-persistent-server"`
	Type               string                 `json:"type" example:"SERVER"`
	MinMemory          int                    `json:"min_memory" example:"1024"`
	MaxMemory          int                    `json:"max_memory" example:"2048"`
	MaxPlayers         int                    `json:"max_players" example:"50"`
	Priority           int                    `json:"priority" example:"10"`
	Tags               []string               `json:"tags"`
	Properties         map[string]interface{} `json:"properties"`
	ServerhostID       *string                `json:"serverhost_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	Workflows          WorkflowsConfig        `json:"workflows"`
	Source             SourceConfig           `json:"source"`
	PlayerCount        int                    `json:"player_count" example:"0"`
	Active             bool                   `json:"active" example:"true"`
	CreatedAt          string                 `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt          string                 `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// UpdatePersistentServerResponse represents the response for updating a persistent server
// @Description Response for updating a persistent server
type UpdatePersistentServerResponse struct {
	PersistentServerID string                 `json:"persistent_server_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name               string                 `json:"name" example:"my-persistent-server"`
	Type               string                 `json:"type" example:"SERVER"`
	MinMemory          int                    `json:"min_memory" example:"1024"`
	MaxMemory          int                    `json:"max_memory" example:"2048"`
	MaxPlayers         int                    `json:"max_players" example:"50"`
	Priority           int                    `json:"priority" example:"10"`
	Tags               []string               `json:"tags"`
	Properties         map[string]interface{} `json:"properties"`
	ServerhostID       *string                `json:"serverhost_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	Workflows          WorkflowsConfig        `json:"workflows"`
	Source             SourceConfig           `json:"source"`
	PlayerCount        int                    `json:"player_count" example:"0"`
	Active             bool                   `json:"active" example:"true"`
	CreatedAt          string                 `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt          string                 `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// PersistentServerSummary represents a summary of a persistent server for listing
// @Description Summary of a persistent server for listing
type PersistentServerSummary struct {
	PersistentServerID string                 `json:"persistent_server_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name               string                 `json:"name" example:"my-persistent-server"`
	Type               string                 `json:"type" example:"SERVER"`
	MinMemory          int                    `json:"min_memory" example:"1024"`
	MaxMemory          int                    `json:"max_memory" example:"2048"`
	MaxPlayers         int                    `json:"max_players" example:"50"`
	Priority           int                    `json:"priority" example:"10"`
	Tags               []string               `json:"tags"`
	Properties         map[string]interface{} `json:"properties"`
	ServerhostID       *string                `json:"serverhost_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	Workflows          WorkflowsConfig        `json:"workflows"`
	Source             SourceConfig           `json:"source"`
	PlayerCount        int                    `json:"player_count" example:"0"`
	Active             bool                   `json:"active" example:"true"`
	CreatedAt          string                 `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt          string                 `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// ListPersistentServersResponse represents the response for listing persistent servers
// @Description Response for listing persistent servers
type ListPersistentServersResponse struct {
	PersistentServers []PersistentServerSummary `json:"persistent_servers"`
	Count             int                       `json:"count" example:"5"`
}

// DeletePersistentServerResponse represents the response for deleting a persistent server
// @Description Response for deleting a persistent server
type DeletePersistentServerResponse struct {
	PersistentServerID string `json:"persistent_server_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name               string `json:"name" example:"my-persistent-server"`
	Message            string `json:"message" example:"Persistent server deleted successfully"`
}
