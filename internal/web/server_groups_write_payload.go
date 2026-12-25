package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"controller-v2/internal/models"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
)

type serverGroupWritePayload struct {
	Name               string
	Type               string
	MinMemory          int32
	MaxMemory          int32
	MaxPlayers         int32
	Priority           int32
	Tags               []string
	Properties         []byte
	DeploymentStrategy string
	DeploymentConfig   []byte
	ScalingConfig      []byte
	WorkflowsConfig    []byte
	SourceType         string
	BlueprintID        pgtype.UUID
	Image              pgtype.Text
	Active             bool
}

type serverGroupWriteInput struct {
	Name         string
	ExistingName *string
	Type         string
	MinMemory    int
	MaxMemory    int
	MaxPlayers   int
	Priority     int
	Tags         []string
	Properties   map[string]interface{}
	Deployment   models.DeploymentConfig
	Scaling      models.ScalingConfig
	Workflows    models.WorkflowsConfig
	Source       models.SourceConfig
	Active       bool
}

func serverGroupCreateWriteInput(req models.CreateServerGroupRequest) serverGroupWriteInput {
	return serverGroupWriteInput{
		Name:       req.Name,
		Type:       req.Type,
		MinMemory:  req.MinMemory,
		MaxMemory:  req.MaxMemory,
		MaxPlayers: req.MaxPlayers,
		Priority:   req.Priority,
		Tags:       req.Tags,
		Properties: req.Properties,
		Deployment: req.Deployment,
		Scaling:    req.Scaling,
		Workflows:  req.Workflows,
		Source:     req.Source,
		Active:     req.Active,
	}
}

func serverGroupUpdateWriteInput(req models.UpdateServerGroupRequest, existingName string) serverGroupWriteInput {
	return serverGroupWriteInput{
		Name:         req.Name,
		ExistingName: &existingName,
		Type:         req.Type,
		MinMemory:    req.MinMemory,
		MaxMemory:    req.MaxMemory,
		MaxPlayers:   req.MaxPlayers,
		Priority:     req.Priority,
		Tags:         req.Tags,
		Properties:   req.Properties,
		Deployment:   req.Deployment,
		Scaling:      req.Scaling,
		Workflows:    req.Workflows,
		Source:       req.Source,
		Active:       req.Active,
	}
}

func (s *HTTPNetworkScopedRequest) buildServerGroupWritePayload(
	ctx context.Context,
	writer http.ResponseWriter,
	req serverGroupWriteInput,
) (*serverGroupWritePayload, bool) {
	if !s.validateServerGroupWriteRequest(writer, req) {
		return nil, false
	}

	blueprintUUID, ok := s.resolveServerGroupBlueprintID(ctx, writer, req.Source)
	if !ok {
		return nil, false
	}

	propertiesJSON, deploymentConfigJSON, scalingConfigJSON, workflowsConfigJSON, ok := s.marshalServerGroupWriteConfigs(writer, req)
	if !ok {
		return nil, false
	}

	return &serverGroupWritePayload{
		Name:               req.Name,
		Type:               req.Type,
		MinMemory:          int32(req.MinMemory),
		MaxMemory:          int32(req.MaxMemory),
		MaxPlayers:         int32(req.MaxPlayers),
		Priority:           int32(req.Priority),
		Tags:               req.Tags,
		Properties:         propertiesJSON,
		DeploymentStrategy: req.Deployment.Strategy,
		DeploymentConfig:   deploymentConfigJSON,
		ScalingConfig:      scalingConfigJSON,
		WorkflowsConfig:    workflowsConfigJSON,
		SourceType:         req.Source.Type,
		BlueprintID:        blueprintUUID,
		Image:              pgtype.Text{String: stringPtrToString(req.Source.Image), Valid: req.Source.Image != nil},
		Active:             req.Active,
	}, true
}

func (s *HTTPNetworkScopedRequest) validateServerGroupWriteRequest(writer http.ResponseWriter, req serverGroupWriteInput) bool {
	message := validateServerGroupWriteInput(req)
	if message == "" {
		return true
	}
	respondWithError(writer, http.StatusBadRequest, message)
	return false
}

func validateServerGroupWriteInput(req serverGroupWriteInput) string {
	if message := validateServerGroupInt32Fields(req); message != "" {
		return message
	}
	if message := validateServerGroupIdentityAndCapacity(req); message != "" {
		return message
	}
	if message := validateServerGroupSource(req.Source); message != "" {
		return message
	}
	return validateServerGroupScaling(req.Scaling)
}

func validateServerGroupInt32Fields(req serverGroupWriteInput) string {
	switch {
	case !fitsInt32(req.MinMemory):
		return "Min memory is out of range for a 32-bit integer"
	case !fitsInt32(req.MaxMemory):
		return "Max memory is out of range for a 32-bit integer"
	case !fitsInt32(req.MaxPlayers):
		return "Max players is out of range for a 32-bit integer"
	case !fitsInt32(req.Priority):
		return "Priority is out of range for a 32-bit integer"
	default:
		return ""
	}
}

func validateServerGroupIdentityAndCapacity(req serverGroupWriteInput) string {
	if err := validateServerNameForWrite(req.Name, req.ExistingName); err != nil {
		return "Server group " + err.Error()
	}
	switch {
	case req.Type == "":
		return "Server group type is required"
	case !util.IsValidServerType(req.Type):
		return "Server group type must be either 'SERVER' or 'PROXY'"
	case req.MinMemory <= 0:
		return "Min memory must be greater than 0"
	case req.MaxMemory <= 0:
		return "Max memory must be greater than 0"
	case req.MinMemory > req.MaxMemory:
		return "Min memory cannot be greater than max memory"
	case req.MaxPlayers <= 0:
		return "Max players must be greater than 0"
	case req.Deployment.Strategy == "":
		return "Deployment strategy is required"
	default:
		return ""
	}
}

func validateServerGroupSource(source models.SourceConfig) string {
	switch {
	case source.Type == "":
		return "Source type is required"
	case source.Type == util.SourceTypeBlueprint && source.Blueprint == nil:
		return "Blueprint ID is required when source type is 'blueprint'"
	case source.Type == util.SourceTypeImage && source.Image == nil:
		return "Image is required when source type is 'image'"
	case !util.IsValidSourceType(source.Type):
		return "Source type must be either 'blueprint' or 'image'"
	default:
		return ""
	}
}

func validateServerGroupScaling(scaling models.ScalingConfig) string {
	switch {
	case scaling.MinServers < 0:
		return "Min servers cannot be negative"
	case scaling.MaxServers <= 0:
		return "Max servers must be greater than 0"
	case scaling.MaxServers > models.MaxServerGroupServers:
		return fmt.Sprintf("Max servers cannot be greater than %d", models.MaxServerGroupServers)
	case scaling.MinServers > scaling.MaxServers:
		return "Min servers cannot be greater than max servers"
	case scaling.AvailableSlots > models.MaxServerGroupAvailableSlots:
		return fmt.Sprintf("Available slots cannot be greater than %d", models.MaxServerGroupAvailableSlots)
	case !scaling.ScalingMode.IsValid():
		return "Scaling mode must be either 'SLOTS' or 'SERVERS'"
	case scaling.PlayerThreshold <= 0 || scaling.PlayerThreshold > 1:
		return "Player threshold must be between 0 and 1"
	default:
		return ""
	}
}

func (s *HTTPNetworkScopedRequest) resolveServerGroupBlueprintID(
	ctx context.Context,
	writer http.ResponseWriter,
	source models.SourceConfig,
) (pgtype.UUID, bool) {
	var blueprintUUID pgtype.UUID
	if source.Blueprint == nil {
		return blueprintUUID, true
	}

	if err := blueprintUUID.Scan(*source.Blueprint); err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid blueprint ID format")
		return pgtype.UUID{}, false
	}

	if _, ok := s.loadBlueprintForNetwork(ctx, writer, blueprintUUID); !ok {
		return pgtype.UUID{}, false
	}

	return blueprintUUID, true
}

func (s *HTTPNetworkScopedRequest) marshalServerGroupWriteConfigs(
	writer http.ResponseWriter,
	req serverGroupWriteInput,
) (propertiesJSON []byte, deploymentConfigJSON []byte, scalingConfigJSON []byte, workflowsConfigJSON []byte, ok bool) {
	propertiesJSON, err := json.Marshal(req.Properties)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid properties format")
		return nil, nil, nil, nil, false
	}
	if err := validatePropertiesSize(propertiesJSON); err != nil {
		respondWithError(writer, http.StatusBadRequest, err.Error())
		return nil, nil, nil, nil, false
	}

	deploymentConfigJSON, err = json.Marshal(req.Deployment)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid deployment config format")
		return nil, nil, nil, nil, false
	}

	scalingConfigJSON, err = json.Marshal(req.Scaling)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid scaling config format")
		return nil, nil, nil, nil, false
	}

	workflowsConfigJSON, err = json.Marshal(req.Workflows)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid workflows config format")
		return nil, nil, nil, nil, false
	}

	return propertiesJSON, deploymentConfigJSON, scalingConfigJSON, workflowsConfigJSON, true
}
