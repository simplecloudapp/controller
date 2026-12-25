// Package models defines HTTP request and response payloads for the controller API.
package models

// CreateBlueprintRequest represents the request to create a new blueprint
// @Description Request to create a new blueprint
type CreateBlueprintRequest struct {
	Name             string        `json:"name" example:"example-blueprint"`
	Configurator     string        `json:"configurator" example:"example-configurator"`
	MinecraftVersion string        `json:"minecraft_version" example:"1.20.1"`
	ServerURL        string        `json:"server_url" example:"https://example.com/server"`
	ServerSoftware   string        `json:"server_software" example:"paper"`
	SoftwareVersion  string        `json:"software_version" example:"1.20.1"`
	RuntimeConfig    RuntimeConfig `json:"runtime_config"`
	WorkflowSteps    []string      `json:"workflow_steps"`
}

// UpdateBlueprintRequest represents the request to update an existing blueprint
// @Description Request to update an existing blueprint
type UpdateBlueprintRequest struct {
	Name             string        `json:"name" example:"example-blueprint"`
	Configurator     string        `json:"configurator" example:"example-configurator"`
	MinecraftVersion string        `json:"minecraft_version" example:"1.20.1"`
	ServerURL        string        `json:"server_url" example:"https://example.com/server"`
	ServerSoftware   string        `json:"server_software" example:"paper"`
	SoftwareVersion  string        `json:"software_version" example:"1.20.1"`
	RuntimeConfig    RuntimeConfig `json:"runtime_config"`
	WorkflowSteps    []string      `json:"workflow_steps"`
}

// PatchBlueprintRequest represents the request to partially update an existing blueprint
// @Description Request to partially update an existing blueprint
type PatchBlueprintRequest struct {
	Name             *string        `json:"name,omitempty" example:"example-blueprint"`
	Configurator     *string        `json:"configurator,omitempty" example:"example-configurator"`
	MinecraftVersion *string        `json:"minecraft_version,omitempty" example:"1.20.1"`
	ServerURL        *string        `json:"server_url,omitempty" example:"https://example.com/server"`
	ServerSoftware   *string        `json:"server_software,omitempty" example:"paper"`
	SoftwareVersion  *string        `json:"software_version,omitempty" example:"1.20.1"`
	RuntimeConfig    *RuntimeConfig `json:"runtime_config,omitempty"`
	WorkflowSteps    []string       `json:"workflow_steps,omitempty"`
}

// RuntimeConfig represents the configuration for the runtime environment
// @Description Configuration for the runtime environment
type RuntimeConfig struct {
	Type string                 `json:"type" example:"java"`
	With map[string]interface{} `json:"with"`
}

// CreateBlueprintResponse represents the response for creating a new blueprint
// @Description Response for creating a new blueprint
type CreateBlueprintResponse struct {
	BlueprintID      string        `json:"blueprint_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name             string        `json:"name" example:"example-blueprint"`
	Configurator     string        `json:"configurator" example:"example-configurator"`
	MinecraftVersion string        `json:"minecraft_version" example:"1.20.1"`
	ServerURL        string        `json:"server_url" example:"https://example.com/server"`
	ServerSoftware   string        `json:"server_software" example:"paper"`
	SoftwareVersion  string        `json:"software_version" example:"1.20.1"`
	RuntimeConfig    RuntimeConfig `json:"runtime_config"`
	WorkflowSteps    []string      `json:"workflow_steps"`
	CreatedAt        string        `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt        string        `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// UpdateBlueprintResponse represents the response for updating a blueprint
// @Description Response for updating a blueprint
type UpdateBlueprintResponse struct {
	BlueprintID      string        `json:"blueprint_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name             string        `json:"name" example:"example-blueprint"`
	Configurator     string        `json:"configurator" example:"example-configurator"`
	MinecraftVersion string        `json:"minecraft_version" example:"1.20.1"`
	ServerURL        string        `json:"server_url" example:"https://example.com/server"`
	ServerSoftware   string        `json:"server_software" example:"paper"`
	SoftwareVersion  string        `json:"software_version" example:"1.20.1"`
	RuntimeConfig    RuntimeConfig `json:"runtime_config"`
	WorkflowSteps    []string      `json:"workflow_steps"`
	CreatedAt        string        `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt        string        `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// BlueprintSummary represents a summary of a blueprint for listing
// @Description Summary of a blueprint for listing
type BlueprintSummary struct {
	BlueprintID      string        `json:"blueprint_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name             string        `json:"name" example:"example-blueprint"`
	Configurator     string        `json:"configurator" example:"example-configurator"`
	MinecraftVersion string        `json:"minecraft_version" example:"1.20.1"`
	ServerURL        string        `json:"server_url" example:"https://example.com/server"`
	ServerSoftware   string        `json:"server_software" example:"paper"`
	SoftwareVersion  string        `json:"software_version" example:"1.20.1"`
	RuntimeConfig    RuntimeConfig `json:"runtime_config"`
	WorkflowSteps    []string      `json:"workflow_steps"`
	CreatedAt        string        `json:"created_at" example:"2023-01-01T12:00:00Z"`
	UpdatedAt        string        `json:"updated_at" example:"2023-01-01T12:00:00Z"`
}

// ListBlueprintsResponse represents the response for listing blueprints
// @Description Response for listing blueprints
type ListBlueprintsResponse struct {
	Blueprints []BlueprintSummary `json:"blueprints"`
	Count      int                `json:"count" example:"5"`
}

// DeleteBlueprintResponse represents the response for deleting a blueprint
// @Description Response for deleting a blueprint
type DeleteBlueprintResponse struct {
	BlueprintID string `json:"blueprint_id" example:"123e4567-e89b-12d3-a456-426614174000"`
	Name        string `json:"name" example:"example-blueprint"`
	Message     string `json:"message" example:"Blueprint deleted successfully"`
}
