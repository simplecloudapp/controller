package web

import (
	"context"
	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/wideevent"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
)

var validSourceTypes = map[string]bool{
	"URL":      true,
	"MODRINTH": true,
	"SPIGOT":   true,
	"HANGAR":   true,
}

// handleCreatePlugin godoc
// @Summary Create a new plugin
// @Description Create a new plugin for a network
// @Tags plugins
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.CreatePluginRequest true "Plugin details"
// @Success 201 {object} models.PluginResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID create_plugin
// @Router /v0/plugins [post]
func (s *HTTPNetworkScopedRequest) handleCreatePlugin(writer http.ResponseWriter, request *http.Request) {

	var req models.CreatePluginRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	// Validate network credentials from headers

	// Validate request body
	if req.Name == "" {
		respondWithError(writer, http.StatusBadRequest, "Plugin name is required")
		return
	}

	if len(req.Name) > 100 {
		respondWithError(writer, http.StatusBadRequest, "Plugin name must be 100 characters or less")
		return
	}

	if req.SourceType == "" {
		respondWithError(writer, http.StatusBadRequest, "Source type is required")
		return
	}

	// Validate source type
	if !validSourceTypes[req.SourceType] {
		respondWithError(writer, http.StatusBadRequest, "Source type is invalid")
		return
	}

	if req.SourceValue == "" {
		respondWithError(writer, http.StatusBadRequest, "Source value is required")
		return
	}

	networkUUID := s.queries.NetworkID()

	// Create the plugin
	plugin, err := s.createPlugin(request.Context(), db.CreatePluginParams{
		McNetworkID: networkUUID,
		Name:        req.Name,
		SourceType:  req.SourceType,
		SourceValue: req.SourceValue,
	})
	if err != nil {
		if isUniqueViolation(err) {
			respondWithError(writer, http.StatusConflict, "Plugin with this name already exists")
			return
		}
		respondWithInternalError(writer, err, "Failed to create plugin")
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.PluginID = plugin.ID.String()
	}

	response := s.convertPluginToResponse(plugin)

	respondWithJSON(writer, http.StatusCreated, response)
}

// handleUpdatePlugin godoc
// @Summary Update a plugin
// @Description Update an existing plugin
// @Tags plugins
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param plugin_id query string true "Plugin ID"
// @Param request body models.UpdatePluginRequest true "Plugin details"
// @Success 200 {object} models.PluginResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_plugin
// @Router /v0/plugins [put]
func (s *HTTPNetworkScopedRequest) handleUpdatePlugin(writer http.ResponseWriter, request *http.Request) {

	var req models.UpdatePluginRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	// Validate network credentials from headers

	pluginUUID, ok := getRequiredUUIDParam(writer, request, "plugin_id")
	if !ok {
		return
	}
	pluginID := pluginUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.PluginID = pluginID
	}

	if _, ok := s.loadPluginForNetwork(request.Context(), writer, pluginUUID); !ok {
		return
	}

	// Validate request body
	if req.Name == "" {
		respondWithError(writer, http.StatusBadRequest, "Plugin name is required")
		return
	}

	if len(req.Name) > 100 {
		respondWithError(writer, http.StatusBadRequest, "Plugin name must be 100 characters or less")
		return
	}

	if req.SourceType == "" {
		respondWithError(writer, http.StatusBadRequest, "Source type is required")
		return
	}

	// Validate source type
	if !validSourceTypes[req.SourceType] {
		respondWithError(writer, http.StatusBadRequest, "Source type is invalid")
		return
	}

	if req.SourceValue == "" {
		respondWithError(writer, http.StatusBadRequest, "Source value is required")
		return
	}

	// Update the plugin
	plugin, err := s.updatePlugin(request.Context(), db.UpdatePluginByNetworkParams{
		ID:          pluginUUID,
		Name:        req.Name,
		SourceType:  req.SourceType,
		SourceValue: req.SourceValue,
	})
	if err != nil {
		if isNoRows(err) {
			respondWithError(writer, http.StatusNotFound, "Plugin not found")
			return
		}
		if isUniqueViolation(err) {
			respondWithError(writer, http.StatusConflict, "Plugin with this name already exists")
			return
		}
		respondWithInternalError(writer, err, "Failed to update plugin")
		return
	}

	response := s.convertPluginToResponse(plugin)

	respondWithJSON(writer, http.StatusOK, response)
}

// handleListPlugins godoc
// @Summary List plugins
// @Description Get a list of plugins for a network
// @Tags plugins
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.ListPluginsResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_plugins
// @Router /v0/plugins [get]
func (s *HTTPNetworkScopedRequest) handleListPlugins(writer http.ResponseWriter, request *http.Request) {

	// Validate network credentials from headers

	// Get plugins for the network
	plugins, err := s.queries.ListPlugins(request.Context())
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve plugins")
		return
	}

	// Convert to response format
	var pluginList []models.PluginResponse
	for _, plugin := range plugins {
		pluginList = append(pluginList, s.convertPluginToResponse(plugin))
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		count := len(pluginList)
		event.ResultCount = &count
	}

	response := models.ListPluginsResponse{
		Plugins: pluginList,
		Count:   len(pluginList),
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleDeletePlugin godoc
// @Summary Delete a plugin
// @Description Delete an existing plugin
// @Tags plugins
// @Param X-Network-ID header string true "Network ID"
// @Param plugin_id query string true "Plugin ID"
// @Success 200 {object} models.DeletePluginResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_plugin
// @Router /v0/plugins [delete]
func (s *HTTPNetworkScopedRequest) handleDeletePlugin(writer http.ResponseWriter, request *http.Request) {

	// Validate network credentials from headers

	pluginUUID, ok := getRequiredUUIDParam(writer, request, "plugin_id")
	if !ok {
		return
	}
	pluginID := pluginUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.PluginID = pluginID
	}

	// Check if plugin exists and get its details first
	plugin, ok := s.loadPluginForNetwork(request.Context(), writer, pluginUUID)
	if !ok {
		return
	}

	// Delete the plugin (cascade will delete assignments)
	if err := s.deletePlugin(request.Context(), pluginUUID); err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to delete plugin")
		return
	}

	response := models.DeletePluginResponse{
		PluginID: plugin.ID.String(),
		Name:     plugin.Name,
		Message:  "Plugin deleted successfully",
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// Helper function to convert database Plugin to response model
func (s *HTTPNetworkScopedRequest) convertPluginToResponse(plugin db.Plugin) models.PluginResponse {
	return models.PluginResponse{
		ID:          plugin.ID.String(),
		McNetworkID: plugin.McNetworkID.String(),
		Name:        plugin.Name,
		SourceType:  plugin.SourceType,
		SourceValue: plugin.SourceValue,
		CreatedAt:   formatTimestamptz(plugin.CreatedAt),
		UpdatedAt:   formatTimestamptz(plugin.UpdatedAt),
	}
}

// createPlugin creates a plugin.
func (s *HTTPNetworkScopedRequest) createPlugin(ctx context.Context, params db.CreatePluginParams) (db.Plugin, error) {
	var plugin db.Plugin
	err := s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		var err error
		plugin, err = queries.CreatePlugin(ctx, params)
		if err != nil {
			return err
		}
		return s.recordPluginWriteAuditEvent(ctx, queries, audit.ActionPluginsCreate, nil, &plugin)
	})
	return plugin, err
}

// updatePlugin replaces a plugin's name and source.
func (s *HTTPNetworkScopedRequest) updatePlugin(ctx context.Context, params db.UpdatePluginByNetworkParams) (db.Plugin, error) {
	var plugin db.Plugin
	err := s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		// Lock the row so the audit event compares against what is replaced.
		existing, err := queries.GetPluginForUpdate(ctx, params.ID)
		if err != nil {
			return err
		}
		plugin, err = queries.UpdatePlugin(ctx, params)
		if err != nil {
			return err
		}
		return s.recordPluginWriteAuditEvent(ctx, queries, audit.ActionPluginsUpdate, &existing, &plugin)
	})
	return plugin, err
}

// deletePlugin deletes a plugin and, by cascade, its assignments.
func (s *HTTPNetworkScopedRequest) deletePlugin(ctx context.Context, pluginID pgtype.UUID) error {
	return s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		// Lock the row so the audit event records what is deleted.
		existing, err := queries.GetPluginForUpdate(ctx, pluginID)
		if err != nil {
			return scopedLookupOperationError(err, "Plugin not found", "Failed to retrieve plugin")
		}
		if err := queries.DeletePlugin(ctx, pluginID); err != nil {
			return err
		}
		return s.recordPluginWriteAuditEvent(ctx, queries, audit.ActionPluginsDelete, &existing, nil)
	})
}
