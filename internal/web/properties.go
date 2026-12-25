package web

import (
	"context"
	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/events"
	"controller-v2/internal/models"
	serverpkg "controller-v2/internal/server"
	"controller-v2/internal/wideevent"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
)

type serverPropertiesMutationStage string

const (
	serverPropertiesMutationStageUpdate   serverPropertiesMutationStage = "update"
	serverPropertiesMutationStageRetrieve serverPropertiesMutationStage = "retrieve"
	serverPropertiesMutationStageDecode   serverPropertiesMutationStage = "decode"
	serverPropertiesMutationStageConfig   serverPropertiesMutationStage = "config"
)

type serverPropertiesMutationError struct {
	stage serverPropertiesMutationStage
	cause error
}

func (e serverPropertiesMutationError) Error() string {
	return e.cause.Error()
}

func (e serverPropertiesMutationError) Unwrap() error {
	return e.cause
}

type serverPropertiesMutationResult struct {
	previousServer    db.Server
	server            db.Server
	properties        map[string]interface{}
	configs           *serverpkg.Configs
	propertiesChanged bool
}

// handleUpdateServerGroupProperties godoc
// @Summary Replace server group properties
// @Description Replace entire properties object for a server group
// @Tags server-groups
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string true "Server Group ID"
// @Param request body models.UpdatePropertiesRequest true "Properties to set"
// @Success 200 {object} models.UpdatePropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_server_group_properties
// @Router /v0/server-groups/properties [put]
func (s *HTTPNetworkScopedRequest) handleUpdateServerGroupProperties(writer http.ResponseWriter, request *http.Request) {

	serverGroupUUID, ok := getRequiredUUIDParam(writer, request, "server_group_id")
	if !ok {
		return
	}
	serverGroupID := serverGroupUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = serverGroupID
	}

	var req models.UpdatePropertiesRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	propertiesJSON, err := json.Marshal(req.Properties)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid properties format")
		return
	}

	updatedServerGroup, err := s.queries.UpdateServerGroupProperties(request.Context(), serverGroupUUID, propertiesJSON)
	if err != nil {
		s.respondScopedLookupError(writer, err, "Server group not found", "Failed to update properties")
		return
	}

	properties, err := decodePropertiesBytes(updatedServerGroup.Properties)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to decode server group properties")
		return
	}

	response := models.UpdatePropertiesResponse{
		Properties: properties,
		Message:    "Properties updated successfully",
	}
	config, err := s.convertServerGroupToProtoConfig(updatedServerGroup)
	if err == nil {
		s.publisher.ServerGroupUpdated(s.networkID, updatedServerGroup.ID.String(), config)
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handlePatchServerGroupProperties godoc
// @Summary Merge server group properties
// @Description Merge/update specific property keys for a server group (deep merge)
// @Tags server-groups
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string true "Server Group ID"
// @Param request body models.PatchPropertiesRequest true "Properties to merge"
// @Success 200 {object} models.PatchPropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID patch_server_group_properties
// @Router /v0/server-groups/properties [patch]
func (s *HTTPNetworkScopedRequest) handlePatchServerGroupProperties(writer http.ResponseWriter, request *http.Request) {

	serverGroupUUID, ok := getRequiredUUIDParam(writer, request, "server_group_id")
	if !ok {
		return
	}
	serverGroupID := serverGroupUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = serverGroupID
	}

	var req models.PatchPropertiesRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	updatedServerGroup, err := s.mutateServerGroupProperties(request.Context(), serverGroupUUID, func(existing []byte) ([]byte, error) {
		return patchProperties(existing, req.Properties)
	})
	if err != nil {
		if !s.respondWithOperationError(writer, err) {
			respondWithInternalError(writer, err, "Failed to update properties")
		}
		return
	}

	properties, err := decodePropertiesBytes(updatedServerGroup.Properties)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to decode server group properties")
		return
	}

	response := models.PatchPropertiesResponse{
		Properties: properties,
		Message:    "Properties patched successfully",
	}

	config, err := s.convertServerGroupToProtoConfig(updatedServerGroup)
	if err == nil {
		s.publisher.ServerGroupUpdated(s.networkID, updatedServerGroup.ID.String(), config)
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleDeleteServerGroupProperties godoc
// @Summary Delete server group property keys
// @Description Delete specific property keys from a server group
// @Tags server-groups
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string true "Server Group ID"
// @Param request body models.DeletePropertiesRequest true "Keys to delete"
// @Success 200 {object} models.DeletePropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_server_group_properties
// @Router /v0/server-groups/properties [delete]
func (s *HTTPNetworkScopedRequest) handleDeleteServerGroupProperties(writer http.ResponseWriter, request *http.Request) {

	serverGroupUUID, ok := getRequiredUUIDParam(writer, request, "server_group_id")
	if !ok {
		return
	}
	serverGroupID := serverGroupUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = serverGroupID
	}

	var req models.DeletePropertiesRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if len(req.Keys) == 0 {
		respondWithError(writer, http.StatusBadRequest, "At least one key is required")
		return
	}

	var deletedKeys []string
	updatedServerGroup, err := s.mutateServerGroupProperties(request.Context(), serverGroupUUID, func(existing []byte) ([]byte, error) {
		var err error
		var properties []byte
		properties, deletedKeys, err = deleteProperties(existing, req.Keys)
		return properties, err
	})
	if err != nil {
		if !s.respondWithOperationError(writer, err) {
			respondWithInternalError(writer, err, "Failed to update properties")
		}
		return
	}

	updatedProperties, err := decodePropertiesBytes(updatedServerGroup.Properties)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to decode server group properties")
		return
	}

	response := models.DeletePropertiesResponse{
		Properties:  updatedProperties,
		Message:     "Properties deleted successfully",
		DeletedKeys: deletedKeys,
	}

	config, err := s.convertServerGroupToProtoConfig(updatedServerGroup)
	if err == nil {
		s.publisher.ServerGroupUpdated(s.networkID, updatedServerGroup.ID.String(), config)
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleUpdateServerProperties godoc
// @Summary Replace server properties
// @Description Replace entire properties object for a server
// @Tags servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_id query string true "Server ID"
// @Param request body models.UpdatePropertiesRequest true "Properties to set"
// @Success 200 {object} models.UpdatePropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_server_properties
// @Router /v0/servers/properties [put]
func (s *HTTPNetworkScopedRequest) handleUpdateServerProperties(writer http.ResponseWriter, request *http.Request) {

	serverUUID, ok := getRequiredUUIDParam(writer, request, "server_id")
	if !ok {
		return
	}
	serverID := serverUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerID = serverID
	}

	var req models.UpdatePropertiesRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	propertiesJSON, err := json.Marshal(req.Properties)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid properties format")
		return
	}

	serverRecord, ok := s.loadServerForNetwork(request.Context(), writer, serverUUID)
	if !ok {
		return
	}
	if err := s.requireServerPermissionForRecord(writer, auth.ActionWrite, serverRecord); err != nil {
		return
	}

	result, err := s.executeServerPropertiesMutation(request.Context(), serverUUID, func([]byte) ([]byte, error) {
		return propertiesJSON, nil
	})
	if err != nil {
		var mutationErr serverPropertiesMutationError
		if errors.As(err, &mutationErr) && mutationErr.stage == serverPropertiesMutationStageUpdate && isNoRows(err) {
			respondWithError(writer, http.StatusNotFound, "Server not found")
			return
		}
		s.respondWithServerPropertiesMutationError(writer, err, false)
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.Add(events.ServerChangeLogFields(serverRecord, &result.server)...)
	}

	response := models.UpdatePropertiesResponse{
		Properties: result.properties,
		Message:    "Properties updated successfully",
	}

	s.publishServerUpdatedIfChanged(result)

	respondWithJSON(writer, http.StatusOK, response)
}

// handlePatchServerProperties godoc
// @Summary Merge server properties
// @Description Merge/update specific property keys for a server (deep merge)
// @Tags servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_id query string true "Server ID"
// @Param request body models.PatchPropertiesRequest true "Properties to merge"
// @Success 200 {object} models.PatchPropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID patch_server_properties
// @Router /v0/servers/properties [patch]
func (s *HTTPNetworkScopedRequest) handlePatchServerProperties(writer http.ResponseWriter, request *http.Request) {

	serverUUID, ok := getRequiredUUIDParam(writer, request, "server_id")
	if !ok {
		return
	}
	serverID := serverUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerID = serverID
	}

	var req models.PatchPropertiesRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	server, ok := s.loadServerForNetwork(request.Context(), writer, serverUUID)
	if !ok {
		return
	}
	if err := s.requireServerPermissionForRecord(writer, auth.ActionWrite, server); err != nil {
		return
	}

	result, err := s.executeServerPropertiesMutation(request.Context(), serverUUID, func(existing []byte) ([]byte, error) {
		return patchProperties(existing, req.Properties)
	})
	if err != nil {
		s.respondWithServerPropertiesMutationError(writer, err, true)
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.Add(events.ServerChangeLogFields(server, &result.server)...)
	}

	response := models.PatchPropertiesResponse{
		Properties: result.properties,
		Message:    "Properties patched successfully",
	}

	s.publishServerUpdatedIfChanged(result)

	respondWithJSON(writer, http.StatusOK, response)
}

// handleDeleteServerProperties godoc
// @Summary Delete server property keys
// @Description Delete specific property keys from a server
// @Tags servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_id query string true "Server ID"
// @Param request body models.DeletePropertiesRequest true "Keys to delete"
// @Success 200 {object} models.DeletePropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_server_properties
// @Router /v0/servers/properties [delete]
func (s *HTTPNetworkScopedRequest) handleDeleteServerProperties(writer http.ResponseWriter, request *http.Request) {

	serverUUID, ok := getRequiredUUIDParam(writer, request, "server_id")
	if !ok {
		return
	}
	serverID := serverUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerID = serverID
	}

	var req models.DeletePropertiesRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if len(req.Keys) == 0 {
		respondWithError(writer, http.StatusBadRequest, "At least one key is required")
		return
	}

	server, ok := s.loadServerForNetwork(request.Context(), writer, serverUUID)
	if !ok {
		return
	}
	if err := s.requireServerPermissionForRecord(writer, auth.ActionDelete, server); err != nil {
		return
	}

	var deletedKeys []string
	result, err := s.executeServerPropertiesMutation(request.Context(), serverUUID, func(existing []byte) ([]byte, error) {
		properties, deleted, err := deleteProperties(existing, req.Keys)
		deletedKeys = deleted
		return properties, err
	})
	if err != nil {
		s.respondWithServerPropertiesMutationError(writer, err, true)
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.Add(events.ServerChangeLogFields(server, &result.server)...)
	}

	response := models.DeletePropertiesResponse{
		Properties:  result.properties,
		Message:     "Properties deleted successfully",
		DeletedKeys: deletedKeys,
	}

	s.publishServerUpdatedIfChanged(result)

	respondWithJSON(writer, http.StatusOK, response)
}

func (s *HTTPNetworkScopedRequest) executeServerPropertiesMutation(
	ctx context.Context,
	serverID pgtype.UUID,
	mutate func([]byte) ([]byte, error),
) (serverPropertiesMutationResult, error) {
	var result serverPropertiesMutationResult
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		// Read and merge under the same row lock used by general server patches.
		existing, err := txQueries.GetServerForUpdate(ctx, serverID)
		if err != nil {
			return scopedLookupOperationError(err, "Server not found", "Failed to retrieve server")
		}
		propertiesJSON, err := mutate(existing.Properties)
		if err != nil {
			return invalidOperationError("Invalid properties format")
		}
		unchanged, err := propertiesEqual(existing.Properties, propertiesJSON)
		if err != nil {
			return serverPropertiesMutationError{
				stage: serverPropertiesMutationStageDecode,
				cause: err,
			}
		}
		if unchanged {
			result, err = unchangedServerPropertiesResult(existing)
			return err
		}
		result, err = writeChangedServerProperties(ctx, txQueries, existing, propertiesJSON)
		return err
	})
	return result, err
}

func unchangedServerPropertiesResult(existing db.Server) (serverPropertiesMutationResult, error) {
	properties, err := decodePropertiesBytes(existing.Properties)
	if err != nil {
		return serverPropertiesMutationResult{}, serverPropertiesMutationError{
			stage: serverPropertiesMutationStageDecode,
			cause: err,
		}
	}
	return serverPropertiesMutationResult{
		previousServer: existing,
		server:         existing,
		properties:     properties,
	}, nil
}

func writeChangedServerProperties(
	ctx context.Context,
	txQueries dbscope.NetworkQueries,
	existing db.Server,
	propertiesJSON []byte,
) (serverPropertiesMutationResult, error) {
	if err := txQueries.UpdateServerProperties(ctx, existing.ID, propertiesJSON); err != nil {
		return serverPropertiesMutationResult{}, serverPropertiesMutationError{
			stage: serverPropertiesMutationStageUpdate,
			cause: err,
		}
	}

	serverRecord, err := txQueries.GetServer(ctx, existing.ID)
	if err != nil {
		return serverPropertiesMutationResult{}, serverPropertiesMutationError{
			stage: serverPropertiesMutationStageRetrieve,
			cause: err,
		}
	}

	properties, err := decodePropertiesBytes(serverRecord.Properties)
	if err != nil {
		return serverPropertiesMutationResult{}, serverPropertiesMutationError{
			stage: serverPropertiesMutationStageDecode,
			cause: err,
		}
	}

	configs, err := serverpkg.FetchConfigs(ctx, txQueries, &serverRecord)
	if err != nil {
		return serverPropertiesMutationResult{}, serverPropertiesMutationError{
			stage: serverPropertiesMutationStageConfig,
			cause: err,
		}
	}
	return serverPropertiesMutationResult{
		previousServer:    existing,
		server:            serverRecord,
		properties:        properties,
		configs:           configs,
		propertiesChanged: true,
	}, nil
}

func (s *HTTPNetworkScopedRequest) publishServerUpdatedIfChanged(result serverPropertiesMutationResult) {
	if !result.propertiesChanged {
		return
	}
	if result.configs == nil {
		return
	}
	s.publisher.ServerUpdated(
		s.networkID,
		&result.server,
		result.configs.Base,
		result.configs.Group,
		result.configs.Persistent,
		&result.previousServer,
	)
}

func (s *HTTPNetworkScopedRequest) respondWithServerPropertiesMutationError(
	writer http.ResponseWriter,
	err error,
	notFoundOnRetrieve bool,
) {
	if s.respondWithOperationError(writer, err) {
		return
	}
	var mutationErr serverPropertiesMutationError
	if !errors.As(err, &mutationErr) {
		respondWithInternalError(writer, err, "Failed to update properties")
		return
	}

	switch mutationErr.stage {
	case serverPropertiesMutationStageRetrieve:
		if notFoundOnRetrieve && isNoRows(mutationErr.cause) {
			respondWithError(writer, http.StatusNotFound, "Server not found")
			return
		}
		respondWithInternalError(writer, mutationErr.cause, "Failed to retrieve server")
	case serverPropertiesMutationStageDecode:
		respondWithInternalError(writer, mutationErr.cause, "Failed to decode server properties")
	case serverPropertiesMutationStageConfig:
		respondWithInternalError(writer, mutationErr.cause, "Failed to fetch server configs")
	default:
		respondWithInternalError(writer, mutationErr.cause, "Failed to update properties")
	}
}

// handleUpdatePersistentServerProperties godoc
// @Summary Replace persistent server properties
// @Description Replace entire properties object for a persistent server
// @Tags persistent-servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param persistent_server_id query string true "Persistent Server ID"
// @Param request body models.UpdatePropertiesRequest true "Properties to set"
// @Success 200 {object} models.UpdatePropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_persistent_server_properties
// @Router /v0/persistent-servers/properties [put]
func (s *HTTPNetworkScopedRequest) handleUpdatePersistentServerProperties(writer http.ResponseWriter, request *http.Request) {

	persistentServerUUID, ok := getRequiredUUIDParam(writer, request, "persistent_server_id")
	if !ok {
		return
	}
	persistentServerID := persistentServerUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.PersistentServerID = persistentServerID
	}

	var req models.UpdatePropertiesRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	propertiesJSON, err := json.Marshal(req.Properties)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid properties format")
		return
	}
	properties, err := decodePropertiesBytes(propertiesJSON)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to decode persistent server properties")
		return
	}

	if _, ok := s.loadPersistentServerForNetwork(request.Context(), writer, persistentServerUUID); !ok {
		return
	}

	if _, err := s.mutatePersistentServerProperties(request.Context(), persistentServerUUID, func([]byte) ([]byte, error) {
		return propertiesJSON, nil
	}); err != nil {
		if !s.respondWithOperationError(writer, err) {
			respondWithInternalError(writer, err, "Failed to update properties")
		}
		return
	}

	response := models.UpdatePropertiesResponse{
		Properties: properties,
		Message:    "Properties updated successfully",
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handlePatchPersistentServerProperties godoc
// @Summary Merge persistent server properties
// @Description Merge/update specific property keys for a persistent server (deep merge)
// @Tags persistent-servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param persistent_server_id query string true "Persistent Server ID"
// @Param request body models.PatchPropertiesRequest true "Properties to merge"
// @Success 200 {object} models.PatchPropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID patch_persistent_server_properties
// @Router /v0/persistent-servers/properties [patch]
func (s *HTTPNetworkScopedRequest) handlePatchPersistentServerProperties(writer http.ResponseWriter, request *http.Request) {

	persistentServerUUID, ok := getRequiredUUIDParam(writer, request, "persistent_server_id")
	if !ok {
		return
	}
	persistentServerID := persistentServerUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.PersistentServerID = persistentServerID
	}

	var req models.PatchPropertiesRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if _, ok := s.loadPersistentServerForNetwork(request.Context(), writer, persistentServerUUID); !ok {
		return
	}

	properties, err := s.mutatePersistentServerProperties(request.Context(), persistentServerUUID, func(existing []byte) ([]byte, error) {
		return patchProperties(existing, req.Properties)
	})
	if err != nil {
		if !s.respondWithOperationError(writer, err) {
			respondWithInternalError(writer, err, "Failed to update properties")
		}
		return
	}

	response := models.PatchPropertiesResponse{
		Properties: properties,
		Message:    "Properties patched successfully",
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleDeletePersistentServerProperties godoc
// @Summary Delete persistent server property keys
// @Description Delete specific property keys from a persistent server
// @Tags persistent-servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param persistent_server_id query string true "Persistent Server ID"
// @Param request body models.DeletePropertiesRequest true "Keys to delete"
// @Success 200 {object} models.DeletePropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_persistent_server_properties
// @Router /v0/persistent-servers/properties [delete]
func (s *HTTPNetworkScopedRequest) handleDeletePersistentServerProperties(writer http.ResponseWriter, request *http.Request) {

	persistentServerUUID, ok := getRequiredUUIDParam(writer, request, "persistent_server_id")
	if !ok {
		return
	}
	persistentServerID := persistentServerUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.PersistentServerID = persistentServerID
	}

	var req models.DeletePropertiesRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if len(req.Keys) == 0 {
		respondWithError(writer, http.StatusBadRequest, "At least one key is required")
		return
	}

	if _, ok := s.loadPersistentServerForNetwork(request.Context(), writer, persistentServerUUID); !ok {
		return
	}

	var deletedKeys []string
	updatedProperties, err := s.mutatePersistentServerProperties(request.Context(), persistentServerUUID, func(existing []byte) ([]byte, error) {
		var err error
		var properties []byte
		properties, deletedKeys, err = deleteProperties(existing, req.Keys)
		return properties, err
	})
	if err != nil {
		if !s.respondWithOperationError(writer, err) {
			respondWithInternalError(writer, err, "Failed to update properties")
		}
		return
	}

	response := models.DeletePropertiesResponse{
		Properties:  updatedProperties,
		Message:     "Properties deleted successfully",
		DeletedKeys: deletedKeys,
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// deepMergeProperties performs a deep merge of two property maps
func deepMergeProperties(existing, updates map[string]interface{}) map[string]interface{} {
	result := make(map[string]interface{})

	// Copy existing properties
	for k, v := range existing {
		result[k] = v
	}

	// Merge updates
	for k, v := range updates {
		if existingVal, exists := result[k]; exists {
			// If both are maps, recursively merge
			if existingMap, ok := existingVal.(map[string]interface{}); ok {
				if updateMap, ok := v.(map[string]interface{}); ok {
					result[k] = deepMergeProperties(existingMap, updateMap)
					continue
				}
			}
		}
		// Otherwise, overwrite
		result[k] = v
	}

	return result
}

// Merge and delete decisions must see the row locked by this transaction. The
// targeted write also keeps property replacement independent of other fields.
func (s *HTTPNetworkScopedRequest) mutateServerGroupProperties(ctx context.Context, id pgtype.UUID, mutate func([]byte) ([]byte, error)) (db.ServerGroup, error) {
	var updated db.ServerGroup
	err := s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		existing, err := queries.GetServerGroupForUpdate(ctx, id)
		if err != nil {
			return scopedLookupOperationError(err, "Server group not found", "Failed to retrieve server group")
		}
		properties, err := mutate(existing.Properties)
		if err != nil {
			return invalidOperationError("Invalid properties format")
		}
		updated, err = queries.UpdateServerGroupProperties(ctx, id, properties)
		return err
	})
	return updated, err
}
