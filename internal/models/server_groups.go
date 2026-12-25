package models

// DeploymentConfig represents the deployment configuration for a server group
// @Description Deployment configuration for a server group
type DeploymentConfig struct {
	Strategy string           `json:"strategy" example:"whitelist"`
	Hosts    []DeploymentHost `json:"hosts"`
}

// DeploymentHost represents a host in the deployment configuration
// @Description Host configuration for deployment
type DeploymentHost struct {
	Name     string `json:"name" example:"main-host-1"`
	Priority int    `json:"priority" example:"1"`
}

// ScalingMode represents the scaling strategy mode.
// @Description Scaling mode for server groups
type ScalingMode string

const (
	// ScalingModeSlots scales based on the number of available player slots.
	ScalingModeSlots ScalingMode = "SLOTS"
	// ScalingModeServers scales based on the number of server instances.
	ScalingModeServers ScalingMode = "SERVERS"
)

// IsValid reports whether the scaling mode is supported.
func (m ScalingMode) IsValid() bool {
	switch m {
	case ScalingModeSlots, ScalingModeServers:
		return true
	default:
		return false
	}
}

// MaxServerGroupServers is the largest min_servers or max_servers a server group may set.
// The maximum tags on ScalingConfig repeat it for the OpenAPI spec.
const MaxServerGroupServers = 1000

// MaxServerGroupAvailableSlots is the largest available_slots a server group may set.
// The maximum tag on ScalingConfig repeats it for the OpenAPI spec.
const MaxServerGroupAvailableSlots = 1_000_000

// ScalingConfig represents the scaling configuration
// @Description Scaling configuration for server groups
type ScalingConfig struct {
	MinServers      int             `json:"min_servers" example:"0" minimum:"0" maximum:"1000"`
	MaxServers      int             `json:"max_servers" example:"3" minimum:"1" maximum:"1000"`
	ScalingMode     ScalingMode     `json:"scaling_mode" example:"SERVERS"`
	AvailableSlots  int             `json:"available_slots" example:"10" maximum:"1000000"`
	PlayerThreshold float64         `json:"player_threshold" example:"0.8"`
	ScaleDown       ScaleDownConfig `json:"scale_down"`
}

// ScaleDownConfig represents the scale down configuration
// @Description Scale down configuration
type ScaleDownConfig struct {
	IdleTime      string `json:"idle_time" example:"3m"`
	IgnorePlayers bool   `json:"ignore_players" example:"true"`
}

// WorkflowsConfig represents the workflows configuration
// @Description Workflows configuration for server groups
type WorkflowsConfig struct {
	When   WorkflowWhen `json:"when"`
	Manual []string     `json:"manual"`
}

// WorkflowWhen represents when workflows should be executed
// @Description When workflows should be executed
type WorkflowWhen struct {
	Start []string `json:"start"`
	Stop  []string `json:"stop"`
}

// SourceConfig represents the source configuration
// @Description Source configuration for server groups
type SourceConfig struct {
	Type      string  `json:"type" example:"blueprint" enums:"blueprint,image"`
	Blueprint *string `json:"blueprint,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	Image     *string `json:"image,omitempty" example:"ghcr.io/user/custom-image:latest"`
}

// CreateServerGroupRequest represents the request to create a new server group
// @Description Request to create a new server group
type CreateServerGroupRequest struct {
	Name                string                 `json:"name" example:"lobby"`
	Type                string                 `json:"type" example:"SERVER" enums:"SERVER,PROXY"`
	MinMemory           int                    `json:"min_memory" example:"1024"`
	MaxMemory           int                    `json:"max_memory" example:"2048"`
	MaxPlayers          int                    `json:"max_players" example:"50"`
	Priority            int                    `json:"priority" example:"10"`
	Tags                []string               `json:"tags"`
	Properties          map[string]interface{} `json:"properties"`
	Deployment          DeploymentConfig       `json:"deployment"`
	Scaling             ScalingConfig          `json:"scaling"`
	Workflows           WorkflowsConfig        `json:"workflows"`
	Source              SourceConfig           `json:"source"`
	Plugins             []PluginReferenceInput `json:"plugins,omitempty"`
	PluginCollectionIDs []string               `json:"plugin_collection_ids,omitempty"`
	Active              bool                   `json:"active" example:"true"`
}

// UpdateServerGroupRequest represents the request to update an existing server group
// @Description Request to update an existing server group
type UpdateServerGroupRequest struct {
	Name       string                 `json:"name" example:"lobby"`
	Type       string                 `json:"type" example:"SERVER" enums:"SERVER,PROXY"`
	MinMemory  int                    `json:"min_memory" example:"1024"`
	MaxMemory  int                    `json:"max_memory" example:"2048"`
	MaxPlayers int                    `json:"max_players" example:"50"`
	Priority   int                    `json:"priority" example:"10"`
	Tags       []string               `json:"tags"`
	Properties map[string]interface{} `json:"properties"`
	Deployment DeploymentConfig       `json:"deployment"`
	Scaling    ScalingConfig          `json:"scaling"`
	Workflows  WorkflowsConfig        `json:"workflows"`
	Source     SourceConfig           `json:"source"`
	Active     bool                   `json:"active" example:"true"`
}

// PatchServerGroupRequest represents the request to partially update an existing server group
// @Description Request to partially update an existing server group
type PatchServerGroupRequest struct {
	Name       *string                `json:"name,omitempty" example:"lobby"`
	Type       *string                `json:"type,omitempty" example:"SERVER" enums:"SERVER,PROXY"`
	MinMemory  *int                   `json:"min_memory,omitempty" example:"1024"`
	MaxMemory  *int                   `json:"max_memory,omitempty" example:"2048"`
	MaxPlayers *int                   `json:"max_players,omitempty" example:"50"`
	Priority   *int                   `json:"priority,omitempty" example:"10"`
	Tags       []string               `json:"tags,omitempty"`
	Properties map[string]interface{} `json:"properties,omitempty"`
	Deployment *DeploymentConfig      `json:"deployment,omitempty"`
	Scaling    *ScalingConfig         `json:"scaling,omitempty"`
	Workflows  *WorkflowsConfig       `json:"workflows,omitempty"`
	Source     *SourceConfig          `json:"source,omitempty"`
	Active     *bool                  `json:"active,omitempty" example:"true"`
}

// CreateServerGroupResponse represents the response for creating a new server group
// @Description Response for creating a new server group
type CreateServerGroupResponse struct {
	ServerGroupID string                 `json:"server_group_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name          string                 `json:"name" example:"lobby"`
	Type          string                 `json:"type" example:"SERVER"`
	MinMemory     int                    `json:"min_memory" example:"1024"`
	MaxMemory     int                    `json:"max_memory" example:"2048"`
	MaxPlayers    int                    `json:"max_players" example:"50"`
	Priority      int                    `json:"priority" example:"10"`
	Tags          []string               `json:"tags"`
	Properties    map[string]interface{} `json:"properties"`
	Deployment    DeploymentConfig       `json:"deployment"`
	Scaling       ScalingConfig          `json:"scaling"`
	Workflows     WorkflowsConfig        `json:"workflows"`
	Source        SourceConfig           `json:"source"`
	Active        bool                   `json:"active" example:"true"`
	CreatedAt     string                 `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt     string                 `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// UpdateServerGroupResponse represents the response for updating a server group
// @Description Response for updating a server group
type UpdateServerGroupResponse struct {
	ServerGroupID string                 `json:"server_group_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name          string                 `json:"name" example:"lobby"`
	Type          string                 `json:"type" example:"SERVER"`
	MinMemory     int                    `json:"min_memory" example:"1024"`
	MaxMemory     int                    `json:"max_memory" example:"2048"`
	MaxPlayers    int                    `json:"max_players" example:"50"`
	Priority      int                    `json:"priority" example:"10"`
	Tags          []string               `json:"tags"`
	Properties    map[string]interface{} `json:"properties"`
	Deployment    DeploymentConfig       `json:"deployment"`
	Scaling       ScalingConfig          `json:"scaling"`
	Workflows     WorkflowsConfig        `json:"workflows"`
	Source        SourceConfig           `json:"source"`
	Active        bool                   `json:"active" example:"true"`
	CreatedAt     string                 `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt     string                 `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// ServerGroupStats represents runtime statistics for a server group
// @Description Runtime statistics for a server group
type ServerGroupStats struct {
	TotalServers   int            `json:"total_servers" example:"5"`
	ServersByState map[string]int `json:"servers_by_state"`
	OnlinePlayers  int            `json:"online_players" example:"42"`
}

// ServerGroupSummary represents a summary of a server group for listing
// @Description Summary of a server group for listing
type ServerGroupSummary struct {
	ServerGroupID string                 `json:"server_group_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name          string                 `json:"name" example:"lobby"`
	Type          string                 `json:"type" example:"SERVER"`
	MinMemory     int                    `json:"min_memory" example:"1024"`
	MaxMemory     int                    `json:"max_memory" example:"2048"`
	MaxPlayers    int                    `json:"max_players" example:"50"`
	Priority      int                    `json:"priority" example:"10"`
	Tags          []string               `json:"tags"`
	Properties    map[string]interface{} `json:"properties"`
	Deployment    DeploymentConfig       `json:"deployment"`
	Scaling       ScalingConfig          `json:"scaling"`
	Workflows     WorkflowsConfig        `json:"workflows"`
	Source        SourceConfig           `json:"source"`
	Active        bool                   `json:"active" example:"true"`
	Stats         ServerGroupStats       `json:"stats"`
	CreatedAt     string                 `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt     string                 `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// ListServerGroupsResponse represents the response for listing server groups
// @Description Response for listing server groups
type ListServerGroupsResponse struct {
	ServerGroups []ServerGroupSummary `json:"server_groups"`
	Count        int                  `json:"count" example:"5"`
}

// DeleteServerGroupResponse represents the response for deleting a server group
// @Description Response for deleting a server group
type DeleteServerGroupResponse struct {
	ServerGroupID string `json:"server_group_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name          string `json:"name" example:"lobby"`
	Message       string `json:"message" example:"Server group deleted successfully"`
}

// StopAllServersResponse represents the response for stopping all servers in a group
// @Description Response for stopping all servers in a server group
type StopAllServersResponse struct {
	ServerGroupID  string `json:"server_group_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	ServersStopped int    `json:"servers_stopped" example:"5"`
	Message        string `json:"message" example:"Stop command sent to all servers"`
}

// QueueServerGroupStartRequest represents a request to enqueue one server start for a group.
// @Description Request to enqueue one server start for a server group
type QueueServerGroupStartRequest struct {
	ServerGroupID   *string `json:"server_group_id,omitempty" example:"123e4567-e89b-12d3-a456-426614174000"`
	ServerGroupName *string `json:"server_group_name,omitempty" example:"lobby"`
}

// QueueServerGroupStartResponse represents the response for enqueueing a server group start.
// @Description Response for enqueueing a server group start
type QueueServerGroupStartResponse struct {
	ServerGroupID   string `json:"server_group_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	ServerGroupName string `json:"server_group_name" example:"lobby"`
	QueuedStarts    int    `json:"queued_starts" example:"3"`
	Message         string `json:"message" example:"Server start queued successfully"`
}

const (
	// ManualServerStartStatusPending marks a manual server start that waits for the reconciler.
	// The database sets it as the column default, so no code writes it.
	ManualServerStartStatusPending = "pending"
	// ManualServerStartStatusFailed marks a manual server start the reconciler gave up on. The
	// row stays so the start queue can show why, and the reconciler no longer processes it.
	ManualServerStartStatusFailed = "failed"
)

// ManualServerStartQueueItem represents one persisted manual server start entry.
// @Description Detailed information for one persisted manual server start entry
type ManualServerStartQueueItem struct {
	ID            string  `json:"id" example:"123e4567-e89b-12d3-a456-426614174000"`
	CreatedAt     string  `json:"created_at" example:"2023-01-01T12:00:00Z"`
	Status        string  `json:"status" example:"pending" enums:"pending,failed"`
	FailureReason *string `json:"failure_reason,omitempty" example:"no capacity: group is at maximum servers"`
}

// ServerGroupStartQueueEntry represents queued start demand for one server group.
// @Description Detailed queued start state for one server group
type ServerGroupStartQueueEntry struct {
	ServerGroupID   string                       `json:"server_group_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	ServerGroupName string                       `json:"server_group_name" example:"lobby"`
	QueuedStarts    int                          `json:"queued_starts" example:"2"`
	FailedStarts    int                          `json:"failed_starts" example:"1"`
	TotalStarts     int                          `json:"total_starts" example:"3"`
	Starts          []ManualServerStartQueueItem `json:"starts"`
}

// ListServerGroupStartQueueResponse represents the response for listing queued server group starts.
// @Description Response for listing queued server group starts
type ListServerGroupStartQueueResponse struct {
	Items        []ServerGroupStartQueueEntry `json:"items"`
	Count        int                          `json:"count" example:"2"`
	QueuedStarts int                          `json:"queued_starts" example:"2"`
	FailedStarts int                          `json:"failed_starts" example:"1"`
	TotalStarts  int                          `json:"total_starts" example:"3"`
}

// ClearServerGroupStartQueueResponse represents the response for clearing queued starts for one group.
// @Description Response for clearing queued starts for a server group
type ClearServerGroupStartQueueResponse struct {
	ServerGroupID   string `json:"server_group_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	ServerGroupName string `json:"server_group_name" example:"lobby"`
	Message         string `json:"message" example:"Server start queue cleared successfully"`
}
