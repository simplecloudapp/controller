package web

import (
	"encoding/json"

	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
)

// serverGroupPatchDecision holds the pure result before the shell validates a
// newly requested blueprint against the network.
type serverGroupPatchDecision struct {
	payload           serverGroupWritePayload
	blueprintIDToLoad pgtype.UUID
}

func buildServerGroupPatchDecision(
	existing db.ServerGroup,
	req models.PatchServerGroupRequest,
) (*serverGroupPatchDecision, error) {
	payload, err := buildServerGroupPatchFields(existing, req)
	if err != nil {
		return nil, err
	}

	payload.Properties, err = patchServerGroupProperties(existing.Properties, req.Properties)
	if err != nil {
		return nil, err
	}

	if err := patchServerGroupConfigs(&payload, existing, req); err != nil {
		return nil, err
	}

	blueprintIDToLoad, err := patchServerGroupSource(&payload, existing, req.Source)
	if err != nil {
		return nil, err
	}

	payload.Active = existing.Active
	if req.Active != nil {
		payload.Active = *req.Active
	}

	return &serverGroupPatchDecision{
		payload:           payload,
		blueprintIDToLoad: blueprintIDToLoad,
	}, nil
}

func buildServerGroupPatchFields(
	existing db.ServerGroup,
	req models.PatchServerGroupRequest,
) (serverGroupWritePayload, error) {
	payload := serverGroupWritePayload{
		Name:       existing.Name,
		Type:       existing.Type,
		MinMemory:  existing.MinMemory,
		MaxMemory:  existing.MaxMemory,
		MaxPlayers: existing.MaxPlayers,
		Priority:   existing.Priority,
		Tags:       existing.Tags,
	}

	if err := patchServerGroupName(&payload, existing.Name, req.Name); err != nil {
		return serverGroupWritePayload{}, err
	}
	if err := patchServerGroupType(&payload, req.Type); err != nil {
		return serverGroupWritePayload{}, err
	}
	if err := patchServerGroupMemory(&payload, req.MinMemory, req.MaxMemory); err != nil {
		return serverGroupWritePayload{}, err
	}
	if err := patchServerGroupPlayers(&payload, req.MaxPlayers); err != nil {
		return serverGroupWritePayload{}, err
	}

	if req.Priority != nil {
		payload.Priority = int32(*req.Priority)
	}
	if req.Tags != nil {
		payload.Tags = req.Tags
	}
	return payload, nil
}

func patchServerGroupName(payload *serverGroupWritePayload, existingName string, requested *string) error {
	if requested == nil {
		return nil
	}
	payload.Name = *requested
	if err := validateServerNameForWrite(payload.Name, &existingName); err != nil {
		return invalidOperationError("Server group " + err.Error())
	}
	return nil
}

func patchServerGroupType(payload *serverGroupWritePayload, requested *string) error {
	if requested == nil {
		return nil
	}
	payload.Type = *requested
	if !util.IsValidServerType(payload.Type) {
		return invalidOperationError("Server group type must be either 'SERVER' or 'PROXY'")
	}
	return nil
}

func patchServerGroupMemory(payload *serverGroupWritePayload, minMemory, maxMemory *int) error {
	if minMemory != nil {
		payload.MinMemory = int32(*minMemory)
		if payload.MinMemory <= 0 {
			return invalidOperationError("Min memory must be greater than 0")
		}
	}
	if maxMemory != nil {
		payload.MaxMemory = int32(*maxMemory)
		if payload.MaxMemory <= 0 {
			return invalidOperationError("Max memory must be greater than 0")
		}
	}
	if payload.MinMemory > payload.MaxMemory {
		return invalidOperationError("Min memory cannot be greater than max memory")
	}
	return nil
}

func patchServerGroupPlayers(payload *serverGroupWritePayload, requested *int) error {
	if requested == nil {
		return nil
	}
	payload.MaxPlayers = int32(*requested)
	if payload.MaxPlayers <= 0 {
		return invalidOperationError("Max players must be greater than 0")
	}
	return nil
}

func patchServerGroupProperties(existing []byte, requested map[string]interface{}) ([]byte, error) {
	if requested == nil {
		return existing, nil
	}
	merged, err := mergeProperties(existing, requested)
	if err != nil {
		return nil, invalidOperationError("Invalid properties format: " + err.Error())
	}
	if err := validatePropertiesSize(merged); err != nil {
		return nil, invalidOperationError(err.Error())
	}
	return merged, nil
}

func patchServerGroupConfigs(
	payload *serverGroupWritePayload,
	existing db.ServerGroup,
	req models.PatchServerGroupRequest,
) error {
	deployment, err := patchServerGroupDeployment(existing.DeploymentConfig, req.Deployment)
	if err != nil {
		return err
	}
	payload.DeploymentStrategy = deployment.Strategy
	payload.DeploymentConfig, err = marshalServerGroupPatchConfig(deployment, "deployment")
	if err != nil {
		return err
	}

	scaling, err := patchServerGroupScaling(existing.ScalingConfig, req.Scaling)
	if err != nil {
		return err
	}
	payload.ScalingConfig, err = marshalServerGroupPatchConfig(scaling, "scaling")
	if err != nil {
		return err
	}

	workflows, err := patchServerGroupWorkflows(existing.WorkflowsConfig, req.Workflows)
	if err != nil {
		return err
	}
	payload.WorkflowsConfig, err = marshalServerGroupPatchConfig(workflows, "workflows")
	return err
}

func patchServerGroupDeployment(existing []byte, requested *models.DeploymentConfig) (models.DeploymentConfig, error) {
	if requested != nil {
		if requested.Strategy == "" {
			return models.DeploymentConfig{}, invalidOperationError("Deployment strategy is required")
		}
		return *requested, nil
	}

	var deployment models.DeploymentConfig
	if err := json.Unmarshal(existing, &deployment); err != nil {
		return models.DeploymentConfig{}, internalOperationError(err, "Failed to decode deployment config")
	}
	if deployment.Strategy == "" {
		return models.DeploymentConfig{}, invalidOperationError("Deployment strategy is required")
	}
	return deployment, nil
}

func patchServerGroupScaling(existing []byte, requested *models.ScalingConfig) (models.ScalingConfig, error) {
	var scaling models.ScalingConfig
	if requested != nil {
		scaling = *requested
	} else if err := json.Unmarshal(existing, &scaling); err != nil {
		return models.ScalingConfig{}, internalOperationError(err, "Failed to decode scaling config")
	}

	if message := validateServerGroupScaling(scaling); message != "" {
		return models.ScalingConfig{}, invalidOperationError(message)
	}
	return scaling, nil
}

func patchServerGroupWorkflows(existing []byte, requested *models.WorkflowsConfig) (models.WorkflowsConfig, error) {
	if requested != nil {
		return *requested, nil
	}

	var workflows models.WorkflowsConfig
	if err := json.Unmarshal(existing, &workflows); err != nil {
		return models.WorkflowsConfig{}, internalOperationError(err, "Failed to decode workflows config")
	}
	return workflows, nil
}

func marshalServerGroupPatchConfig(value interface{}, configName string) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, invalidOperationError("Invalid " + configName + " config format")
	}
	return data, nil
}

func patchServerGroupSource(
	payload *serverGroupWritePayload,
	existing db.ServerGroup,
	requested *models.SourceConfig,
) (pgtype.UUID, error) {
	payload.SourceType = existing.SourceType
	if requested != nil && requested.Type != "" {
		payload.SourceType = requested.Type
	}
	if !util.IsValidSourceType(payload.SourceType) {
		return pgtype.UUID{}, invalidOperationError("Source type must be either 'blueprint' or 'image'")
	}

	var blueprintIDToLoad pgtype.UUID
	if requested != nil && requested.Blueprint != nil {
		if err := payload.BlueprintID.Scan(*requested.Blueprint); err != nil {
			return pgtype.UUID{}, invalidOperationError("Invalid blueprint ID format")
		}
		blueprintIDToLoad = payload.BlueprintID
	} else if payload.SourceType == util.SourceTypeBlueprint {
		payload.BlueprintID = existing.BlueprintID
	}

	if requested != nil && requested.Image != nil {
		payload.Image = pgtype.Text{String: *requested.Image, Valid: true}
	} else if payload.SourceType == util.SourceTypeImage {
		payload.Image = existing.Image
	}
	return blueprintIDToLoad, nil
}

func (d *serverGroupPatchDecision) complete() (*serverGroupWritePayload, error) {
	if d.payload.SourceType == util.SourceTypeBlueprint && !d.payload.BlueprintID.Valid {
		return nil, invalidOperationError("Blueprint ID is required when source type is 'blueprint'")
	}
	if d.payload.SourceType == util.SourceTypeImage && !d.payload.Image.Valid {
		return nil, invalidOperationError("Image is required when source type is 'image'")
	}
	return &d.payload, nil
}
