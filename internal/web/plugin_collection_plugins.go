package web

import (
	"context"
	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/pgutil"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
)

// handleCreatePluginCollectionPlugin godoc
// @Summary Add a plugin to a plugin collection
// @Description Add a plugin reference to a plugin collection without modifying existing assignments
// @Tags plugin-collection-plugins
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.CreatePluginCollectionPluginRequest true "Plugin collection plugin details"
// @Success 201 {object} models.PluginCollectionPluginResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID create_plugin_collection_plugin
// @Router /v0/plugin-collection-plugins [post]
func (s *HTTPNetworkScopedRequest) handleCreatePluginCollectionPlugin(writer http.ResponseWriter, request *http.Request) {
	var req models.CreatePluginCollectionPluginRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	pluginCollectionUUID := pgtype.UUID{}
	if err := pluginCollectionUUID.Scan(req.PluginCollectionID); err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid plugin collection ID format")
		return
	}

	pluginCollection, ok := s.loadPluginCollectionForNetwork(request.Context(), writer, pluginCollectionUUID)
	if !ok {
		return
	}

	pluginCollectionPlugin, plugin, err := s.addPluginToCollection(request.Context(), *pluginCollection, req.PluginReferenceInput)
	if err != nil {
		if !s.respondWithOperationError(writer, err) {
			respondWithInternalError(writer, err, "Failed to add plugin to collection")
		}
		return
	}

	respondWithJSON(writer, http.StatusCreated, s.convertPluginCollectionPluginToResponse(pluginCollectionPlugin, plugin))
}

// addPluginToCollection adds a plugin to a collection, creating the plugin
// first if the input describes one that does not exist. Both writes commit
// together.
func (s *HTTPNetworkScopedRequest) addPluginToCollection(
	ctx context.Context,
	collection db.PluginCollection,
	input models.PluginReferenceInput,
) (db.PluginCollectionPlugin, db.Plugin, error) {
	var member db.PluginCollectionPlugin
	var plugin db.Plugin
	err := s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		resolved, err := s.resolvePluginReferenceInput(ctx, queries, input)
		if err != nil {
			return err
		}
		member, err = queries.CreatePluginCollectionPlugin(ctx, db.CreatePluginCollectionPluginParams{
			PluginCollectionID: collection.ID,
			PluginID:           resolved.plugin.ID,
			Version:            resolved.version,
			Required:           resolved.required,
		})
		if err != nil {
			if isUniqueViolation(err) {
				return conflictOperationError("Plugin is already part of this collection")
			}
			return internalOperationError(err, "Failed to add plugin to collection")
		}
		plugin = resolved.plugin
		if resolved.created {
			if err := s.recordPluginWriteAuditEvent(ctx, queries, audit.ActionPluginsCreate, nil, &plugin); err != nil {
				return err
			}
		}
		return s.recordAuditEvent(ctx, queries, pluginCollectionMemberAuditDraft(audit.ActionPluginsAddCollectionPlugin, collection, member, plugin.Name))
	})
	return member, plugin, err
}

// handleListPluginCollectionPlugins godoc
// @Summary List plugins in a plugin collection
// @Description Get the plugins configured for a plugin collection
// @Tags plugin-collection-plugins
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param plugin_collection_id query string true "Plugin Collection ID"
// @Success 200 {object} models.ListPluginCollectionPluginsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_plugin_collection_plugins
// @Router /v0/plugin-collection-plugins [get]
func (s *HTTPNetworkScopedRequest) handleListPluginCollectionPlugins(writer http.ResponseWriter, request *http.Request) {
	pluginCollectionUUID, ok := getRequiredUUIDParam(writer, request, "plugin_collection_id")
	if !ok {
		return
	}

	if _, ok := s.loadPluginCollectionForNetwork(request.Context(), writer, pluginCollectionUUID); !ok {
		return
	}

	items, err := s.queries.ListPluginCollectionPlugins(request.Context(), pluginCollectionUUID)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve plugin collection plugins")
		return
	}

	responseItems := make([]models.PluginCollectionPluginResponse, 0, len(items))
	for _, item := range items {
		responseItems = append(responseItems, s.convertPluginCollectionPluginRowToResponse(item))
	}

	respondWithJSON(writer, http.StatusOK, models.ListPluginCollectionPluginsResponse{
		PluginCollectionPlugins: responseItems,
		Count:                   len(responseItems),
	})
}

// handleDeletePluginCollectionPlugin godoc
// @Summary Delete a plugin from a plugin collection
// @Description Delete a plugin from a plugin collection without deleting existing assignments created from it
// @Tags plugin-collection-plugins
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param plugin_collection_plugin_id query string true "Plugin Collection Plugin ID"
// @Success 200 {object} models.DeletePluginCollectionPluginResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_plugin_collection_plugin
// @Router /v0/plugin-collection-plugins [delete]
func (s *HTTPNetworkScopedRequest) handleDeletePluginCollectionPlugin(writer http.ResponseWriter, request *http.Request) {
	pluginCollectionPluginUUID, ok := getRequiredUUIDParam(writer, request, "plugin_collection_plugin_id")
	if !ok {
		return
	}

	if err := s.removePluginFromCollection(request.Context(), pluginCollectionPluginUUID); err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to delete plugin from collection")
		return
	}

	respondWithJSON(writer, http.StatusOK, models.DeletePluginCollectionPluginResponse{
		PluginCollectionPluginID: pluginCollectionPluginUUID.String(),
		Message:                  "Plugin collection plugin deleted successfully",
	})
}

func (s *HTTPNetworkScopedRequest) convertPluginCollectionPluginToResponse(item db.PluginCollectionPlugin, plugin db.Plugin) models.PluginCollectionPluginResponse {
	return models.PluginCollectionPluginResponse{
		ID:                 item.ID.String(),
		McNetworkID:        item.McNetworkID.String(),
		PluginCollectionID: item.PluginCollectionID.String(),
		PluginID:           item.PluginID.String(),
		PluginName:         plugin.Name,
		SourceType:         plugin.SourceType,
		SourceValue:        plugin.SourceValue,
		Version:            pgutil.TextPtr(item.Version),
		Required:           item.Required,
		CreatedAt:          formatTimestamptz(item.CreatedAt),
		UpdatedAt:          formatTimestamptz(item.UpdatedAt),
	}
}

func (s *HTTPNetworkScopedRequest) convertPluginCollectionPluginRowToResponse(item db.ListPluginCollectionPluginsWithDetailsForCollectionByNetworkRow) models.PluginCollectionPluginResponse {
	return models.PluginCollectionPluginResponse{
		ID:                 item.ID.String(),
		McNetworkID:        item.McNetworkID.String(),
		PluginCollectionID: item.PluginCollectionID.String(),
		PluginID:           item.PluginID.String(),
		PluginName:         item.PluginName,
		SourceType:         item.SourceType,
		SourceValue:        item.SourceValue,
		Version:            pgutil.TextPtr(item.Version),
		Required:           item.Required,
		CreatedAt:          formatTimestamptz(item.CreatedAt),
		UpdatedAt:          formatTimestamptz(item.UpdatedAt),
	}
}

// removePluginFromCollection deletes a plugin collection membership.
func (s *HTTPNetworkScopedRequest) removePluginFromCollection(ctx context.Context, memberID pgtype.UUID) error {
	return s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		// Lock the row so the audit event records what is deleted.
		member, err := queries.GetPluginCollectionPluginForUpdate(ctx, memberID)
		if err != nil {
			return scopedLookupOperationError(err, "Plugin collection plugin not found", "Failed to retrieve plugin collection plugin")
		}
		collection, err := queries.GetPluginCollection(ctx, member.PluginCollectionID)
		if err != nil {
			return internalOperationError(err, "Failed to retrieve plugin collection")
		}
		plugin, err := queries.GetPlugin(ctx, member.PluginID)
		if err != nil {
			return internalOperationError(err, "Failed to retrieve plugin")
		}
		if err := queries.DeletePluginCollectionPlugin(ctx, memberID); err != nil {
			return err
		}
		return s.recordAuditEvent(ctx, queries, pluginCollectionMemberAuditDraft(audit.ActionPluginsRemoveCollectionPlugin, collection, member, plugin.Name))
	})
}
