package web

import (
	"context"
	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/wideevent"
	"encoding/json"
	"net/http"
	"strings"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5/pgtype"
)

// handleCreateBlueprint godoc
// @Summary Create a new blueprint
// @Description Create a new blueprint for a network
// @Tags blueprints
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.CreateBlueprintRequest true "Blueprint details"
// @Success 201 {object} models.CreateBlueprintResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID create_blueprint
// @Router /v0/blueprints [post]
func (s *HTTPNetworkScopedRequest) handleCreateBlueprint(writer http.ResponseWriter, request *http.Request) {

	var req models.CreateBlueprintRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	// Validate network credentials from headers

	writePayload, ok := s.buildBlueprintWritePayload(writer, req)
	if !ok {
		return
	}

	// Create the blueprint
	blueprint, err := s.createBlueprint(request.Context(), db.CreateBlueprintParams{
		Name:             writePayload.Name,
		Configurator:     writePayload.Configurator,
		MinecraftVersion: writePayload.MinecraftVersion,
		ServerUrl:        writePayload.ServerURL,
		ServerSoftware:   writePayload.ServerSoftware,
		SoftwareVersion:  writePayload.SoftwareVersion,
		RuntimeConfig:    writePayload.RuntimeConfig,
		WorkflowSteps:    writePayload.WorkflowSteps,
	})
	if err != nil {
		if isUniqueViolation(err) {
			respondWithError(writer, http.StatusConflict, "Blueprint with this name already exists")
			return
		}
		respondWithInternalError(writer, err, "Failed to create blueprint")
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.BlueprintID = blueprint.ID.String()
	}

	// Parse runtime config back for response
	runtimeConfig, err := decodeBlueprintRuntimeConfig(blueprint.RuntimeConfig)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to decode blueprint runtime config")
		return
	}

	response := models.CreateBlueprintResponse{
		BlueprintID:      blueprint.ID.String(),
		Name:             blueprint.Name,
		Configurator:     blueprint.Configurator,
		MinecraftVersion: blueprint.MinecraftVersion,
		ServerURL:        blueprint.ServerUrl,
		ServerSoftware:   blueprint.ServerSoftware,
		SoftwareVersion:  blueprint.SoftwareVersion,
		RuntimeConfig:    runtimeConfig,
		WorkflowSteps:    blueprint.WorkflowSteps,
		CreatedAt:        formatTimestamptz(blueprint.CreatedAt),
		UpdatedAt:        formatTimestamptz(blueprint.UpdatedAt),
	}

	config, err := s.convertBlueprintToProtoConfig(blueprint)
	if err == nil {
		s.publisher.BlueprintCreated(s.networkID, blueprint.ID.String(), config)
	}

	respondWithJSON(writer, http.StatusCreated, response)
}

// handleUpdateBlueprint godoc
// @Summary Update a blueprint
// @Description Update an existing blueprint
// @Tags blueprints
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param blueprint_id query string true "Blueprint ID"
// @Param request body models.UpdateBlueprintRequest true "Blueprint details"
// @Success 200 {object} models.UpdateBlueprintResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_blueprint
// @Router /v0/blueprints [put]
func (s *HTTPNetworkScopedRequest) handleUpdateBlueprint(writer http.ResponseWriter, request *http.Request) {

	var req models.UpdateBlueprintRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	// Validate network credentials from headers

	blueprintUUID, ok := getRequiredUUIDParam(writer, request, "blueprint_id")
	if !ok {
		return
	}
	blueprintID := blueprintUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.BlueprintID = blueprintID
	}

	if _, ok := s.loadBlueprintForNetwork(request.Context(), writer, blueprintUUID); !ok {
		return
	}

	writePayload, ok := s.buildBlueprintWritePayload(writer, models.CreateBlueprintRequest(req))
	if !ok {
		return
	}

	// Update the blueprint
	blueprint, err := s.updateBlueprint(request.Context(), db.UpdateBlueprintByNetworkParams{
		ID:               blueprintUUID,
		Name:             writePayload.Name,
		Configurator:     writePayload.Configurator,
		MinecraftVersion: writePayload.MinecraftVersion,
		ServerUrl:        writePayload.ServerURL,
		ServerSoftware:   writePayload.ServerSoftware,
		SoftwareVersion:  writePayload.SoftwareVersion,
		RuntimeConfig:    writePayload.RuntimeConfig,
		WorkflowSteps:    writePayload.WorkflowSteps,
	})
	if err != nil {
		if isNoRows(err) {
			respondWithError(writer, http.StatusNotFound, "Blueprint not found")
			return
		}
		if isUniqueViolation(err) {
			respondWithError(writer, http.StatusConflict, "Blueprint with this name already exists")
			return
		}
		respondWithInternalError(writer, err, "Failed to update blueprint")
		return
	}

	// Parse runtime config back for response
	runtimeConfig, err := decodeBlueprintRuntimeConfig(blueprint.RuntimeConfig)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to decode blueprint runtime config")
		return
	}

	response := models.UpdateBlueprintResponse{
		BlueprintID:      blueprint.ID.String(),
		Name:             blueprint.Name,
		Configurator:     blueprint.Configurator,
		MinecraftVersion: blueprint.MinecraftVersion,
		ServerURL:        blueprint.ServerUrl,
		ServerSoftware:   blueprint.ServerSoftware,
		SoftwareVersion:  blueprint.SoftwareVersion,
		RuntimeConfig:    runtimeConfig,
		WorkflowSteps:    blueprint.WorkflowSteps,
		CreatedAt:        formatTimestamptz(blueprint.CreatedAt),
		UpdatedAt:        formatTimestamptz(blueprint.UpdatedAt),
	}

	config, err := s.convertBlueprintToProtoConfig(blueprint)
	if err == nil {
		s.publisher.BlueprintUpdated(s.networkID, blueprint.ID.String(), config)
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handlePatchBlueprint godoc
// @Summary Partially update a blueprint
// @Description Partially update an existing blueprint
// @Tags blueprints
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param blueprint_id query string true "Blueprint ID"
// @Param request body models.PatchBlueprintRequest true "Blueprint fields to update"
// @Success 200 {object} models.UpdateBlueprintResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID patch_blueprint
// @Router /v0/blueprints [patch]
func (s *HTTPNetworkScopedRequest) handlePatchBlueprint(writer http.ResponseWriter, request *http.Request) {

	var req models.PatchBlueprintRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	// Validate network credentials from headers

	blueprintUUID, ok := getRequiredUUIDParam(writer, request, "blueprint_id")
	if !ok {
		return
	}
	blueprintID := blueprintUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.BlueprintID = blueprintID
	}

	blueprint, err := s.patchBlueprint(request.Context(), blueprintUUID, req)
	if err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		if isNoRows(err) {
			respondWithError(writer, http.StatusNotFound, "Blueprint not found")
			return
		}
		if isUniqueViolation(err) {
			respondWithError(writer, http.StatusConflict, "Blueprint with this name already exists")
			return
		}
		respondWithInternalError(writer, err, "Failed to patch blueprint")
		return
	}

	// Parse runtime config back for response
	runtimeConfig, err := decodeBlueprintRuntimeConfig(blueprint.RuntimeConfig)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to decode blueprint runtime config")
		return
	}

	response := models.UpdateBlueprintResponse{
		BlueprintID:      blueprint.ID.String(),
		Name:             blueprint.Name,
		Configurator:     blueprint.Configurator,
		MinecraftVersion: blueprint.MinecraftVersion,
		ServerURL:        blueprint.ServerUrl,
		ServerSoftware:   blueprint.ServerSoftware,
		SoftwareVersion:  blueprint.SoftwareVersion,
		RuntimeConfig:    runtimeConfig,
		WorkflowSteps:    blueprint.WorkflowSteps,
		CreatedAt:        formatTimestamptz(blueprint.CreatedAt),
		UpdatedAt:        formatTimestamptz(blueprint.UpdatedAt),
	}

	config, err := s.convertBlueprintToProtoConfig(blueprint)
	if err == nil {
		s.publisher.BlueprintUpdated(s.networkID, blueprint.ID.String(), config)
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleListBlueprints godoc
// @Summary List blueprints
// @Description Get a list of blueprints for a network
// @Tags blueprints
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.ListBlueprintsResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_blueprints
// @Router /v0/blueprints [get]
func (s *HTTPNetworkScopedRequest) handleListBlueprints(writer http.ResponseWriter, request *http.Request) {

	// Validate network credentials from headers

	// Get blueprints for the network
	blueprints, err := s.queries.ListBlueprints(request.Context())
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve blueprints")
		return
	}

	// Convert to response format
	blueprintList := make([]models.BlueprintSummary, 0)
	for _, blueprint := range blueprints {
		runtimeConfig, decodeErr := decodeBlueprintRuntimeConfig(blueprint.RuntimeConfig)
		if decodeErr != nil {
			respondWithInternalError(writer, decodeErr, "Failed to decode blueprint runtime config")
			return
		}

		blueprintList = append(blueprintList, models.BlueprintSummary{
			BlueprintID:      blueprint.ID.String(),
			Name:             blueprint.Name,
			Configurator:     blueprint.Configurator,
			MinecraftVersion: blueprint.MinecraftVersion,
			ServerURL:        blueprint.ServerUrl,
			ServerSoftware:   blueprint.ServerSoftware,
			SoftwareVersion:  blueprint.SoftwareVersion,
			RuntimeConfig:    runtimeConfig,
			WorkflowSteps:    blueprint.WorkflowSteps,
			CreatedAt:        formatTimestamptz(blueprint.CreatedAt),
			UpdatedAt:        formatTimestamptz(blueprint.UpdatedAt),
		})
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		count := len(blueprintList)
		event.ResultCount = &count
	}

	response := models.ListBlueprintsResponse{
		Blueprints: blueprintList,
		Count:      len(blueprintList),
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleDeleteBlueprint godoc
// @Summary Delete a blueprint
// @Description Delete an existing blueprint
// @Tags blueprints
// @Param X-Network-ID header string true "Network ID"
// @Param blueprint_id query string true "Blueprint ID"
// @Success 200 {object} models.DeleteBlueprintResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_blueprint
// @Router /v0/blueprints [delete]
func (s *HTTPNetworkScopedRequest) handleDeleteBlueprint(writer http.ResponseWriter, request *http.Request) {

	// Validate network credentials from headers

	blueprintUUID, ok := getRequiredUUIDParam(writer, request, "blueprint_id")
	if !ok {
		return
	}
	blueprintID := blueprintUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.BlueprintID = blueprintID
	}

	// Check if blueprint exists and get its details first
	blueprint, ok := s.loadBlueprintForNetwork(request.Context(), writer, blueprintUUID)
	if !ok {
		return
	}

	if err := s.deleteBlueprint(request.Context(), blueprintUUID); err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to delete blueprint")
		return
	}

	response := models.DeleteBlueprintResponse{
		BlueprintID: blueprint.ID.String(),
		Name:        blueprint.Name,
		Message:     "Blueprint deleted successfully",
	}

	config, err := s.convertBlueprintToProtoConfig(*blueprint)
	if err == nil {
		s.publisher.BlueprintDeleted(s.networkID, blueprint.ID.String(), blueprint.Name, config)
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// Helper function to convert database Blueprint to proto BlueprintConfig
func (s *HTTPNetworkScopedRequest) convertBlueprintToProtoConfig(blueprint db.Blueprint) (*pb.BlueprintConfig, error) {
	var runtimeConfig models.RuntimeConfig
	if err := json.Unmarshal(blueprint.RuntimeConfig, &runtimeConfig); err != nil {
		runtimeConfig = models.RuntimeConfig{}
	}

	// Convert runtime config
	runtimeType := pb.RuntimeType_RUNTIME_TYPE_UNSPECIFIED
	switch strings.ToUpper(runtimeConfig.Type) {
	case "JAVA":
		runtimeType = pb.RuntimeType_RUNTIME_TYPE_JAVA
	case "BINARY":
		runtimeType = pb.RuntimeType_RUNTIME_TYPE_BINARY
	}

	// Convert runtime config "with" map
	runtimeWithMap := make(map[string]string)
	for k, v := range runtimeConfig.With {
		if str, ok := v.(string); ok {
			runtimeWithMap[k] = str
		} else if jsonBytes, err := json.Marshal(v); err == nil {
			runtimeWithMap[k] = string(jsonBytes)
		} else {
			runtimeWithMap[k] = ""
		}
	}

	return &pb.BlueprintConfig{
		BlueprintId:      blueprint.ID.String(),
		Name:             blueprint.Name,
		Configurator:     blueprint.Configurator,
		MinecraftVersion: blueprint.MinecraftVersion,
		ServerUrl:        blueprint.ServerUrl,
		ServerSoftware:   blueprint.ServerSoftware,
		SoftwareVersion:  blueprint.SoftwareVersion,
		Runtime: &pb.RuntimeConfig{
			Type: runtimeType,
			With: runtimeWithMap,
		},
		WorkflowSteps: blueprint.WorkflowSteps,
	}, nil
}

// createBlueprint creates a blueprint.
func (s *HTTPNetworkScopedRequest) createBlueprint(ctx context.Context, params db.CreateBlueprintParams) (db.Blueprint, error) {
	var blueprint db.Blueprint
	err := s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		var err error
		blueprint, err = queries.CreateBlueprint(ctx, params)
		if err != nil {
			return err
		}
		return s.recordBlueprintWriteAuditEvent(ctx, queries, audit.ActionBlueprintsCreate, nil, &blueprint)
	})
	return blueprint, err
}

// updateBlueprint replaces a blueprint's fields.
func (s *HTTPNetworkScopedRequest) updateBlueprint(ctx context.Context, params db.UpdateBlueprintByNetworkParams) (db.Blueprint, error) {
	var blueprint db.Blueprint
	err := s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		// Lock the row so the audit event compares against what is replaced.
		existing, err := queries.GetBlueprintForUpdate(ctx, params.ID)
		if err != nil {
			return err
		}
		blueprint, err = queries.UpdateBlueprint(ctx, params)
		if err != nil {
			return err
		}
		return s.recordBlueprintWriteAuditEvent(ctx, queries, audit.ActionBlueprintsUpdate, &existing, &blueprint)
	})
	return blueprint, err
}

// patchBlueprint merges req into the stored blueprint and writes the result.
func (s *HTTPNetworkScopedRequest) patchBlueprint(
	ctx context.Context,
	blueprintID pgtype.UUID,
	req models.PatchBlueprintRequest,
) (db.Blueprint, error) {
	var blueprint db.Blueprint
	err := s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		// Merge into the locked row, which the audit event compares against.
		existing, err := queries.GetBlueprintForUpdate(ctx, blueprintID)
		if err != nil {
			return scopedLookupOperationError(err, "Blueprint not found", "Failed to retrieve blueprint")
		}
		payload, err := blueprintPatchPayload(req, existing)
		if err != nil {
			return err
		}
		// COALESCE in SQL would keep NULL fields, but the payload is already
		// merged, so every field is passed.
		blueprint, err = queries.PatchBlueprint(ctx, db.PatchBlueprintByNetworkParams{
			ID:               blueprintID,
			Name:             payload.Name,
			Configurator:     payload.Configurator,
			MinecraftVersion: payload.MinecraftVersion,
			ServerUrl:        payload.ServerURL,
			ServerSoftware:   payload.ServerSoftware,
			SoftwareVersion:  payload.SoftwareVersion,
			RuntimeConfig:    payload.RuntimeConfig,
			WorkflowSteps:    payload.WorkflowSteps,
		})
		if err != nil {
			return err
		}
		return s.recordBlueprintWriteAuditEvent(ctx, queries, audit.ActionBlueprintsUpdate, &existing, &blueprint)
	})
	return blueprint, err
}

// deleteBlueprint deletes a blueprint that no group or persistent server uses.
func (s *HTTPNetworkScopedRequest) deleteBlueprint(ctx context.Context, blueprintID pgtype.UUID) error {
	return s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		// Lock the row so the audit event records what is deleted.
		existing, err := queries.GetBlueprintForUpdate(ctx, blueprintID)
		if err != nil {
			return scopedLookupOperationError(err, "Blueprint not found", "Failed to retrieve blueprint")
		}
		usage, err := queries.GetBlueprintTotalUsage(ctx, blueprintID)
		if err != nil {
			return internalOperationError(err, "Failed to check blueprint usage")
		}
		if usage > 0 {
			return conflictOperationError("Cannot delete blueprint: it is currently in use")
		}
		if err := queries.DeleteBlueprint(ctx, blueprintID); err != nil {
			return err
		}
		return s.recordBlueprintWriteAuditEvent(ctx, queries, audit.ActionBlueprintsDelete, &existing, nil)
	})
}
