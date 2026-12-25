package web

import (
	"context"
	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
)

// handleCreatePluginCollection godoc
// @Summary Create a plugin collection
// @Description Create a new plugin collection for a network
// @Tags plugin-collections
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.CreatePluginCollectionRequest true "Plugin collection details"
// @Success 201 {object} models.PluginCollectionResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID create_plugin_collection
// @Router /v0/plugin-collections [post]
func (s *HTTPNetworkScopedRequest) handleCreatePluginCollection(writer http.ResponseWriter, request *http.Request) {
	var req models.CreatePluginCollectionRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if req.Name == "" {
		respondWithError(writer, http.StatusBadRequest, "Plugin collection name is required")
		return
	}
	if len(req.Name) > 100 {
		respondWithError(writer, http.StatusBadRequest, "Plugin collection name must be 100 characters or less")
		return
	}

	pluginCollection, err := s.createPluginCollection(request.Context(), db.CreatePluginCollectionParams{
		Name: req.Name,
	})
	if err != nil {
		if isUniqueViolation(err) {
			respondWithError(writer, http.StatusConflict, "Plugin collection with this name already exists")
			return
		}
		respondWithInternalError(writer, err, "Failed to create plugin collection")
		return
	}

	respondWithJSON(writer, http.StatusCreated, s.convertPluginCollectionToResponse(pluginCollection))
}

// handleUpdatePluginCollection godoc
// @Summary Update a plugin collection
// @Description Update an existing plugin collection
// @Tags plugin-collections
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param plugin_collection_id query string true "Plugin Collection ID"
// @Param request body models.UpdatePluginCollectionRequest true "Plugin collection details"
// @Success 200 {object} models.PluginCollectionResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_plugin_collection
// @Router /v0/plugin-collections [put]
func (s *HTTPNetworkScopedRequest) handleUpdatePluginCollection(writer http.ResponseWriter, request *http.Request) {
	var req models.UpdatePluginCollectionRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if req.Name == "" {
		respondWithError(writer, http.StatusBadRequest, "Plugin collection name is required")
		return
	}
	if len(req.Name) > 100 {
		respondWithError(writer, http.StatusBadRequest, "Plugin collection name must be 100 characters or less")
		return
	}

	pluginCollectionUUID, ok := getRequiredUUIDParam(writer, request, "plugin_collection_id")
	if !ok {
		return
	}

	if _, ok := s.loadPluginCollectionForNetwork(request.Context(), writer, pluginCollectionUUID); !ok {
		return
	}

	pluginCollection, err := s.updatePluginCollection(request.Context(), db.UpdatePluginCollectionByNetworkParams{
		ID:   pluginCollectionUUID,
		Name: req.Name,
	})
	if err != nil {
		if isNoRows(err) {
			respondWithError(writer, http.StatusNotFound, "Plugin collection not found")
			return
		}
		if isUniqueViolation(err) {
			respondWithError(writer, http.StatusConflict, "Plugin collection with this name already exists")
			return
		}
		respondWithInternalError(writer, err, "Failed to update plugin collection")
		return
	}

	respondWithJSON(writer, http.StatusOK, s.convertPluginCollectionToResponse(pluginCollection))
}

// handleListPluginCollections godoc
// @Summary List plugin collections
// @Description Get a list of plugin collections for a network
// @Tags plugin-collections
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.ListPluginCollectionsResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_plugin_collections
// @Router /v0/plugin-collections [get]
func (s *HTTPNetworkScopedRequest) handleListPluginCollections(writer http.ResponseWriter, request *http.Request) {
	pluginCollections, err := s.queries.ListPluginCollections(request.Context())
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve plugin collections")
		return
	}

	responseItems := make([]models.PluginCollectionResponse, 0, len(pluginCollections))
	for _, pluginCollection := range pluginCollections {
		responseItems = append(responseItems, s.convertPluginCollectionToResponse(pluginCollection))
	}

	respondWithJSON(writer, http.StatusOK, models.ListPluginCollectionsResponse{
		PluginCollections: responseItems,
		Count:             len(responseItems),
	})
}

// handleDeletePluginCollection godoc
// @Summary Delete a plugin collection
// @Description Delete a plugin collection without deleting existing plugin assignments created from it
// @Tags plugin-collections
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param plugin_collection_id query string true "Plugin Collection ID"
// @Success 200 {object} models.DeletePluginCollectionResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_plugin_collection
// @Router /v0/plugin-collections [delete]
func (s *HTTPNetworkScopedRequest) handleDeletePluginCollection(writer http.ResponseWriter, request *http.Request) {
	pluginCollectionUUID, ok := getRequiredUUIDParam(writer, request, "plugin_collection_id")
	if !ok {
		return
	}

	pluginCollection, ok := s.loadPluginCollectionForNetwork(request.Context(), writer, pluginCollectionUUID)
	if !ok {
		return
	}

	if err := s.deletePluginCollection(request.Context(), pluginCollectionUUID); err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to delete plugin collection")
		return
	}

	respondWithJSON(writer, http.StatusOK, models.DeletePluginCollectionResponse{
		PluginCollectionID: pluginCollection.ID.String(),
		Name:               pluginCollection.Name,
		Message:            "Plugin collection deleted successfully",
	})
}

func (s *HTTPNetworkScopedRequest) convertPluginCollectionToResponse(pluginCollection db.PluginCollection) models.PluginCollectionResponse {
	return models.PluginCollectionResponse{
		ID:          pluginCollection.ID.String(),
		McNetworkID: pluginCollection.McNetworkID.String(),
		Name:        pluginCollection.Name,
		CreatedAt:   formatTimestamptz(pluginCollection.CreatedAt),
		UpdatedAt:   formatTimestamptz(pluginCollection.UpdatedAt),
	}
}

// createPluginCollection creates a plugin collection.
func (s *HTTPNetworkScopedRequest) createPluginCollection(ctx context.Context, params db.CreatePluginCollectionParams) (db.PluginCollection, error) {
	var collection db.PluginCollection
	err := s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		var err error
		collection, err = queries.CreatePluginCollection(ctx, params)
		if err != nil {
			return err
		}
		return s.recordPluginCollectionWriteAuditEvent(ctx, queries, audit.ActionPluginsCreateCollection, nil, &collection)
	})
	return collection, err
}

// updatePluginCollection renames a plugin collection.
func (s *HTTPNetworkScopedRequest) updatePluginCollection(ctx context.Context, params db.UpdatePluginCollectionByNetworkParams) (db.PluginCollection, error) {
	var collection db.PluginCollection
	err := s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		// Lock the row so the audit event compares against what is replaced.
		existing, err := queries.GetPluginCollectionForUpdate(ctx, params.ID)
		if err != nil {
			return err
		}
		collection, err = queries.UpdatePluginCollection(ctx, params)
		if err != nil {
			return err
		}
		return s.recordPluginCollectionWriteAuditEvent(ctx, queries, audit.ActionPluginsUpdateCollection, &existing, &collection)
	})
	return collection, err
}

// deletePluginCollection deletes a plugin collection. Assignments created
// from it stay.
func (s *HTTPNetworkScopedRequest) deletePluginCollection(ctx context.Context, collectionID pgtype.UUID) error {
	return s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		// Lock the row so the audit event records what is deleted.
		existing, err := queries.GetPluginCollectionForUpdate(ctx, collectionID)
		if err != nil {
			return scopedLookupOperationError(err, "Plugin collection not found", "Failed to retrieve plugin collection")
		}
		if err := queries.DeletePluginCollection(ctx, collectionID); err != nil {
			return err
		}
		return s.recordPluginCollectionWriteAuditEvent(ctx, queries, audit.ActionPluginsDeleteCollection, &existing, nil)
	})
}
