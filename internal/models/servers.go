package models

// BlueprintInfo represents blueprint information in server responses
// @Description Blueprint information
type BlueprintInfo struct {
	ID               *string                `json:"id,omitempty"`
	Name             *string                `json:"name,omitempty"`
	Configurator     *string                `json:"configurator,omitempty"`
	MinecraftVersion *string                `json:"minecraft_version,omitempty"`
	ServerURL        *string                `json:"server_url,omitempty"`
	ServerSoftware   *string                `json:"server_software,omitempty"`
	SoftwareVersion  *string                `json:"software_version,omitempty"`
	RuntimeConfig    map[string]interface{} `json:"runtime_config,omitempty"`
	WorkflowSteps    []string               `json:"workflow_steps,omitempty"`
	CreatedAt        *string                `json:"created_at,omitempty"`
	UpdatedAt        *string                `json:"updated_at,omitempty"`
}

// SourceInfo represents source configuration information
// @Description Source configuration information
type SourceInfo struct {
	Type      *string        `json:"type,omitempty"`
	Blueprint *BlueprintInfo `json:"blueprint,omitempty"`
	Image     *string        `json:"image,omitempty"`
}

// ServerGroupInfo represents server group information in server responses
// @Description Server group information
type ServerGroupInfo struct {
	ID                 *string                `json:"id,omitempty"`
	Name               *string                `json:"name,omitempty"`
	Type               *string                `json:"type,omitempty"`
	Tags               []string               `json:"tags,omitempty"`
	Properties         map[string]interface{} `json:"properties,omitempty"`
	DeploymentStrategy *string                `json:"deployment_strategy,omitempty"`
	DeploymentConfig   map[string]interface{} `json:"deployment_config,omitempty"`
	ScalingConfig      map[string]interface{} `json:"scaling_config,omitempty"`
	WorkflowsConfig    map[string]interface{} `json:"workflows_config,omitempty"`
	Source             *SourceInfo            `json:"source,omitempty"`
	CreatedAt          *string                `json:"created_at,omitempty"`
	UpdatedAt          *string                `json:"updated_at,omitempty"`
}

// PersistentServerInfo represents persistent server information in server responses
// @Description Persistent server information
type PersistentServerInfo struct {
	ID           *string                `json:"id,omitempty"`
	Name         *string                `json:"name,omitempty"`
	Type         *string                `json:"type,omitempty"`
	MinMemory    *int                   `json:"min_memory,omitempty"`
	MaxMemory    *int                   `json:"max_memory,omitempty"`
	MaxPlayers   *int                   `json:"max_players,omitempty"`
	Tags         []string               `json:"tags,omitempty"`
	Properties   map[string]interface{} `json:"properties,omitempty"`
	ServerhostID *string                `json:"serverhost_id,omitempty"`
	Workflows    *WorkflowsConfig       `json:"workflows,omitempty"`
	Source       *SourceConfig          `json:"source,omitempty"`
	Active       *bool                  `json:"active,omitempty"`
	CreatedAt    *string                `json:"created_at,omitempty"`
	UpdatedAt    *string                `json:"updated_at,omitempty"`
}

// ServerSummary represents a server in list responses
// @Description Summary of a server for listing
type ServerSummary struct {
	ServerID           string                 `json:"server_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	NetworkID          string                 `json:"network_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	ServerGroupID      *string                `json:"server_group_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	PersistentServerID *string                `json:"persistent_server_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	ServerhostID       *string                `json:"serverhost_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	NumericalID        int32                  `json:"numerical_id" example:"1"`
	IP                 *string                `json:"ip,omitempty" example:"127.0.0.1"`
	Port               *int64                 `json:"port,omitempty" example:"25565"`
	MinMemory          int                    `json:"min_memory" example:"1024"`
	MaxMemory          int                    `json:"max_memory" example:"2048"`
	MaxPlayers         int                    `json:"max_players" example:"20"`
	PlayerCount        int                    `json:"player_count" example:"5"`
	State              string                 `json:"state" example:"AVAILABLE" enums:"QUEUED,PREPARING,STARTING,AVAILABLE,INGAME,STOPPING,CLEANUP,STOPPED"`
	CPUUsage           float64                `json:"cpu_usage" example:"25.5"`
	MemoryUsage        float64                `json:"memory_usage" example:"512.0"`
	HeapUsage          *float64               `json:"heap_usage,omitempty" example:"384.5"` // Used Java heap in MB, absent if the server does not report heap or its last report is over 2 minutes old
	Properties         map[string]interface{} `json:"properties"`
	LastActivity       string                 `json:"last_activity" example:"2023-01-01T12:00:00Z"`
	CreatedAt          string                 `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt          string                 `json:"updated_at" example:"2023-01-01T12:00:00Z"`
	ServerGroup        *ServerGroupInfo       `json:"server_group,omitempty"`
	PersistentServer   *PersistentServerInfo  `json:"persistent_server,omitempty"`
}

// ListServersResponse represents the response for listing servers
// @Description Response for listing servers
type ListServersResponse struct {
	Servers []ServerSummary `json:"servers"`
	Count   int             `json:"count" example:"5"`
}

// StopServerResponse represents the response for stopping a server
// @Description Response for stopping a server
type StopServerResponse struct {
	ServerID string `json:"server_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	State    string `json:"state" example:"STOPPING"`
	Message  string `json:"message" example:"Server stop request sent successfully"`
}

// DeleteServerResponse represents the response for deleting a server row.
// @Description Response for deleting a server row from the database
type DeleteServerResponse struct {
	ServerID string `json:"server_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Message  string `json:"message" example:"Server row deleted successfully"`
}

// PatchServerRequest represents the request to partially update an existing server
// @Description Request to partially update an existing server
type PatchServerRequest struct {
	MinMemory  *int                   `json:"min_memory,omitempty" example:"1024"`
	MaxMemory  *int                   `json:"max_memory,omitempty" example:"2048"`
	MaxPlayers *int                   `json:"max_players,omitempty" example:"50"`
	Properties map[string]interface{} `json:"properties,omitempty"`
	State      *string                `json:"state,omitempty" example:"AVAILABLE" enums:"QUEUED,PREPARING,STARTING,AVAILABLE,INGAME,STOPPING,CLEANUP,STOPPED"`
}

// PatchServerResponse represents the response for patching a server
// @Description Response for patching a server
type PatchServerResponse struct {
	Server ServerSummary `json:"server"`
}

// SendCommandRequest represents a request to send a command to a server
// @Description Request to send a command to a server
type SendCommandRequest struct {
	Command string `json:"command" example:"say Hello World"`
}

// SendCommandResponse represents the response for sending a command to a server
// @Description Response for sending a command to a server
type SendCommandResponse struct {
	ServerID string `json:"server_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Command  string `json:"command" example:"say Hello World"`
	Message  string `json:"message" example:"Command sent successfully"`
}
