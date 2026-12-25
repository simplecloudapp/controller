package web

import (
	"context"
	"encoding/json"
	"net/http"

	"controller-v2/internal/models"
	"controller-v2/internal/network/util"

	"github.com/jackc/pgx/v5/pgtype"
)

type persistentServerWritePayload struct {
	Name            string
	Type            string
	MinMemory       int32
	MaxMemory       int32
	MaxPlayers      int32
	Priority        int32
	Tags            []string
	Properties      []byte
	ServerhostID    pgtype.UUID
	WorkflowsConfig []byte
	SourceType      string
	BlueprintID     pgtype.UUID
	Image           pgtype.Text
	Active          bool
}

type persistentServerWriteInput struct {
	Name         string
	ExistingName *string
	Type         string
	MinMemory    int
	MaxMemory    int
	MaxPlayers   int
	Priority     int
	Tags         []string
	Properties   map[string]interface{}
	ServerhostID *string
	Workflows    models.WorkflowsConfig
	Source       models.SourceConfig
	Active       bool
}

func persistentServerCreateWriteInput(req models.CreatePersistentServerRequest) persistentServerWriteInput {
	return persistentServerWriteInput{
		Name:         req.Name,
		Type:         req.Type,
		MinMemory:    req.MinMemory,
		MaxMemory:    req.MaxMemory,
		MaxPlayers:   req.MaxPlayers,
		Priority:     req.Priority,
		Tags:         req.Tags,
		Properties:   req.Properties,
		ServerhostID: req.ServerhostID,
		Workflows:    req.Workflows,
		Source:       req.Source,
		Active:       req.Active,
	}
}

func persistentServerUpdateWriteInput(req models.UpdatePersistentServerRequest, existingName string) persistentServerWriteInput {
	return persistentServerWriteInput{
		Name:         req.Name,
		ExistingName: &existingName,
		Type:         req.Type,
		MinMemory:    req.MinMemory,
		MaxMemory:    req.MaxMemory,
		MaxPlayers:   req.MaxPlayers,
		Priority:     req.Priority,
		Tags:         req.Tags,
		Properties:   req.Properties,
		ServerhostID: req.ServerhostID,
		Workflows:    req.Workflows,
		Source:       req.Source,
		Active:       req.Active,
	}
}

func (s *HTTPNetworkScopedRequest) buildPersistentServerWritePayload(
	ctx context.Context,
	writer http.ResponseWriter,
	req persistentServerWriteInput,
) (*persistentServerWritePayload, bool) {
	if !s.validatePersistentServerInt32Fields(writer, req) {
		return nil, false
	}
	if !s.validatePersistentServerType(writer, req.Type) {
		return nil, false
	}
	if err := validateServerNameForWrite(req.Name, req.ExistingName); err != nil {
		respondWithError(writer, http.StatusBadRequest, "Persistent server "+err.Error())
		return nil, false
	}
	if !s.validatePersistentServerWriteFields(writer, req.Type, int32(req.MinMemory), int32(req.MaxMemory), int32(req.MaxPlayers), req.Source.Type) {
		return nil, false
	}

	if req.Source.Type == util.SourceTypeBlueprint && req.Source.Blueprint == nil {
		respondWithError(writer, http.StatusBadRequest, "Blueprint ID is required when source type is 'blueprint'")
		return nil, false
	}

	if req.Source.Type == util.SourceTypeImage && req.Source.Image == nil {
		respondWithError(writer, http.StatusBadRequest, "Image is required when source type is 'image'")
		return nil, false
	}

	blueprintID, ok := s.resolvePersistentServerBlueprintID(ctx, writer, req.Source.Blueprint)
	if !ok {
		return nil, false
	}

	serverhostID, ok := s.resolvePersistentServerHostID(ctx, writer, req.ServerhostID)
	if !ok {
		return nil, false
	}

	propertiesJSON, workflowsConfigJSON, ok := s.marshalPersistentServerConfigs(writer, req.Properties, req.Workflows)
	if !ok {
		return nil, false
	}

	return &persistentServerWritePayload{
		Name:            req.Name,
		Type:            req.Type,
		MinMemory:       int32(req.MinMemory),
		MaxMemory:       int32(req.MaxMemory),
		MaxPlayers:      int32(req.MaxPlayers),
		Priority:        int32(req.Priority),
		Tags:            req.Tags,
		Properties:      propertiesJSON,
		ServerhostID:    serverhostID,
		WorkflowsConfig: workflowsConfigJSON,
		SourceType:      req.Source.Type,
		BlueprintID:     blueprintID,
		Image:           pgtype.Text{String: stringPtrToString(req.Source.Image), Valid: req.Source.Image != nil},
		Active:          req.Active,
	}, true
}

func (s *HTTPNetworkScopedRequest) validatePersistentServerInt32Fields(
	writer http.ResponseWriter,
	req persistentServerWriteInput,
) bool {
	if !fitsInt32(req.MinMemory) {
		respondWithError(writer, http.StatusBadRequest, "Min memory is out of range for a 32-bit integer")
		return false
	}
	if !fitsInt32(req.MaxMemory) {
		respondWithError(writer, http.StatusBadRequest, "Max memory is out of range for a 32-bit integer")
		return false
	}
	if !fitsInt32(req.MaxPlayers) {
		respondWithError(writer, http.StatusBadRequest, "Max players is out of range for a 32-bit integer")
		return false
	}
	if !fitsInt32(req.Priority) {
		respondWithError(writer, http.StatusBadRequest, "Priority is out of range for a 32-bit integer")
		return false
	}
	return true
}

func (s *HTTPNetworkScopedRequest) validatePersistentServerWriteFields(
	writer http.ResponseWriter,
	_ string,
	minMemory int32,
	maxMemory int32,
	maxPlayers int32,
	sourceType string,
) bool {
	if minMemory <= 0 {
		respondWithError(writer, http.StatusBadRequest, "Min memory must be greater than 0")
		return false
	}

	if maxMemory <= 0 {
		respondWithError(writer, http.StatusBadRequest, "Max memory must be greater than 0")
		return false
	}

	if minMemory > maxMemory {
		respondWithError(writer, http.StatusBadRequest, "Min memory cannot be greater than max memory")
		return false
	}

	if maxPlayers <= 0 {
		respondWithError(writer, http.StatusBadRequest, "Max players must be greater than 0")
		return false
	}

	if sourceType == "" {
		return true
	}

	if !util.IsValidSourceType(sourceType) {
		respondWithError(writer, http.StatusBadRequest, "Source type must be either 'blueprint' or 'image'")
		return false
	}

	return true
}

func (s *HTTPNetworkScopedRequest) validatePersistentServerType(writer http.ResponseWriter, serverType string) bool {
	if serverType == "" {
		respondWithError(writer, http.StatusBadRequest, "Persistent server type is required")
		return false
	}
	if !util.IsValidServerType(serverType) {
		respondWithError(writer, http.StatusBadRequest, "Persistent server type must be either 'SERVER' or 'PROXY'")
		return false
	}
	return true
}

func (s *HTTPNetworkScopedRequest) resolvePersistentServerBlueprintID(
	ctx context.Context,
	writer http.ResponseWriter,
	blueprintID *string,
) (pgtype.UUID, bool) {
	if blueprintID == nil {
		return pgtype.UUID{}, true
	}

	resolved := pgtype.UUID{}
	if err := resolved.Scan(*blueprintID); err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid blueprint ID format")
		return pgtype.UUID{}, false
	}
	if _, ok := s.loadBlueprintForNetwork(ctx, writer, resolved); !ok {
		return pgtype.UUID{}, false
	}

	return resolved, true
}

func (s *HTTPNetworkScopedRequest) resolvePersistentServerHostID(
	ctx context.Context,
	writer http.ResponseWriter,
	serverhostID *string,
) (pgtype.UUID, bool) {
	if serverhostID == nil {
		return pgtype.UUID{}, true
	}

	resolved := pgtype.UUID{}
	if err := resolved.Scan(*serverhostID); err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid serverhost ID format")
		return pgtype.UUID{}, false
	}
	if _, ok := s.loadServerhostForNetwork(ctx, writer, resolved); !ok {
		return pgtype.UUID{}, false
	}

	return resolved, true
}

func (s *HTTPNetworkScopedRequest) marshalPersistentServerConfigs(
	writer http.ResponseWriter,
	properties map[string]interface{},
	workflows models.WorkflowsConfig,
) ([]byte, []byte, bool) {
	propertiesJSON, err := json.Marshal(properties)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid properties format")
		return nil, nil, false
	}
	if err := validatePropertiesSize(propertiesJSON); err != nil {
		respondWithError(writer, http.StatusBadRequest, err.Error())
		return nil, nil, false
	}

	workflowsConfigJSON, err := json.Marshal(workflows)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid workflows config format")
		return nil, nil, false
	}

	return propertiesJSON, workflowsConfigJSON, true
}
