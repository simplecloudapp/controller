package web

import (
	"encoding/json"

	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
)

// persistentServerPatchDecision holds the pure result before the shell checks
// a newly requested blueprint against the network.
type persistentServerPatchDecision struct {
	payload               persistentServerWritePayload
	blueprintIDToLoad     pgtype.UUID
	requestedServerhostID *string
}

// persistentServerHostPatchDecision holds the pure result before the shell
// checks a newly requested serverhost against the network.
type persistentServerHostPatchDecision struct {
	payload            persistentServerWritePayload
	serverhostIDToLoad pgtype.UUID
}

func buildPersistentServerPatchDecision(
	existing db.PersistentServer,
	req models.PatchPersistentServerRequest,
) (*persistentServerPatchDecision, error) {
	payload, err := buildPersistentServerPatchFields(existing, req)
	if err != nil {
		return nil, err
	}

	payload.Properties, err = patchPersistentServerProperties(existing.Properties, req.Properties)
	if err != nil {
		return nil, err
	}

	payload.WorkflowsConfig, err = patchPersistentServerWorkflows(existing.WorkflowsConfig, req.Workflows)
	if err != nil {
		return nil, err
	}

	blueprintIDToLoad, err := patchPersistentServerSource(&payload, existing, req.Source)
	if err != nil {
		return nil, err
	}

	payload.ServerhostID = existing.ServerhostID
	payload.Active = existing.Active
	if req.Active != nil {
		payload.Active = *req.Active
	}

	return &persistentServerPatchDecision{
		payload:               payload,
		blueprintIDToLoad:     blueprintIDToLoad,
		requestedServerhostID: req.ServerhostID,
	}, nil
}

func buildPersistentServerPatchFields(
	existing db.PersistentServer,
	req models.PatchPersistentServerRequest,
) (persistentServerWritePayload, error) {
	payload := persistentServerWritePayload{
		Name:       existing.Name,
		Type:       existing.Type,
		MinMemory:  existing.MinMemory,
		MaxMemory:  existing.MaxMemory,
		MaxPlayers: existing.MaxPlayers,
		Priority:   existing.Priority,
		Tags:       existing.Tags,
	}

	if err := patchPersistentServerName(&payload, existing.Name, req.Name); err != nil {
		return persistentServerWritePayload{}, err
	}
	if err := patchPersistentServerType(&payload, req.Type); err != nil {
		return persistentServerWritePayload{}, err
	}
	patchPersistentServerNumbers(&payload, req)
	if err := validatePersistentServerPatchNumbers(payload); err != nil {
		return persistentServerWritePayload{}, err
	}
	return payload, nil
}

func patchPersistentServerName(
	payload *persistentServerWritePayload,
	existingName string,
	requested *string,
) error {
	if requested == nil {
		return nil
	}
	payload.Name = *requested
	if err := validateServerNameForWrite(payload.Name, &existingName); err != nil {
		return invalidOperationError("Persistent server " + err.Error())
	}
	return nil
}

func patchPersistentServerType(payload *persistentServerWritePayload, requested *string) error {
	if requested == nil {
		return nil
	}
	payload.Type = *requested
	if payload.Type == "" {
		return invalidOperationError("Persistent server type is required")
	}
	if !util.IsValidServerType(payload.Type) {
		return invalidOperationError("Persistent server type must be either 'SERVER' or 'PROXY'")
	}
	return nil
}

func patchPersistentServerNumbers(
	payload *persistentServerWritePayload,
	req models.PatchPersistentServerRequest,
) {
	if req.MinMemory != nil {
		payload.MinMemory = int32(*req.MinMemory)
	}
	if req.MaxMemory != nil {
		payload.MaxMemory = int32(*req.MaxMemory)
	}
	if req.MaxPlayers != nil {
		payload.MaxPlayers = int32(*req.MaxPlayers)
	}
	if req.Priority != nil {
		payload.Priority = int32(*req.Priority)
	}
	if req.Tags != nil {
		payload.Tags = req.Tags
	}
}

func validatePersistentServerPatchNumbers(payload persistentServerWritePayload) error {
	if payload.MinMemory <= 0 {
		return invalidOperationError("Min memory must be greater than 0")
	}
	if payload.MaxMemory <= 0 {
		return invalidOperationError("Max memory must be greater than 0")
	}
	if payload.MinMemory > payload.MaxMemory {
		return invalidOperationError("Min memory cannot be greater than max memory")
	}
	if payload.MaxPlayers <= 0 {
		return invalidOperationError("Max players must be greater than 0")
	}
	return nil
}

func patchPersistentServerProperties(
	existing []byte,
	requested map[string]interface{},
) ([]byte, error) {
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

func patchPersistentServerWorkflows(
	existing []byte,
	requested *models.WorkflowsConfig,
) ([]byte, error) {
	var workflows models.WorkflowsConfig
	if requested != nil {
		workflows = *requested
	} else if err := json.Unmarshal(existing, &workflows); err != nil {
		return nil, internalOperationError(err, "Failed to decode workflows config")
	}

	data, err := json.Marshal(workflows)
	if err != nil {
		return nil, invalidOperationError("Invalid workflows config format")
	}
	return data, nil
}

func patchPersistentServerSource(
	payload *persistentServerWritePayload,
	existing db.PersistentServer,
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

func (d *persistentServerPatchDecision) afterBlueprint() (*persistentServerHostPatchDecision, error) {
	if d.payload.SourceType == util.SourceTypeBlueprint && !d.payload.BlueprintID.Valid {
		return nil, invalidOperationError("Blueprint ID is required when source type is 'blueprint'")
	}
	if d.payload.SourceType == util.SourceTypeImage && !d.payload.Image.Valid {
		return nil, invalidOperationError("Image is required when source type is 'image'")
	}

	var serverhostIDToLoad pgtype.UUID
	if d.requestedServerhostID != nil {
		if err := d.payload.ServerhostID.Scan(*d.requestedServerhostID); err != nil {
			return nil, invalidOperationError("Invalid serverhost ID format")
		}
		serverhostIDToLoad = d.payload.ServerhostID
	}

	return &persistentServerHostPatchDecision{
		payload:            d.payload,
		serverhostIDToLoad: serverhostIDToLoad,
	}, nil
}

func (d *persistentServerHostPatchDecision) complete() *persistentServerWritePayload {
	return &d.payload
}
