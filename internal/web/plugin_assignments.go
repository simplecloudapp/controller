package web

import (
	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/pgutil"
	"controller-v2/internal/wideevent"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
)

// handleCreatePluginAssignment godoc
// @Summary Create a new plugin assignment
// @Description Assign a plugin to a server group or persistent server. You can either provide a plugin_id to use an existing plugin, or provide plugin_name, source_type, and source_value to find or create the plugin automatically.
// @Tags plugin-assignments
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.CreatePluginAssignmentRequest true "Plugin assignment details. Either plugin_id OR (plugin_name + source_type + source_value) must be provided."
// @Success 201 {object} models.PluginAssignmentResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID create_plugin_assignment
// @Router /v0/plugin-assignments [post]
func (s *HTTPNetworkScopedRequest) handleCreatePluginAssignment(writer http.ResponseWriter, request *http.Request) {

	var req models.CreatePluginAssignmentRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	parsedTarget, ok := s.parseSinglePluginTarget(
		request.Context(),
		writer,
		req.ServerGroupID,
		req.PersistentServerID,
		"Cannot assign to both server_group_id and persistent_server_id",
	)
	if !ok {
		return
	}

	var assignment db.PluginAssignment
	var plugin db.Plugin
	err := s.withNetworkTransaction(request.Context(), func(txQueries dbscope.NetworkQueries) error {
		if err := s.lockPluginTargets(request.Context(), txQueries, []pluginInstallationTarget{parsedTarget.target}); err != nil {
			return err
		}

		resolved, err := s.resolvePluginReferenceInput(request.Context(), txQueries, models.PluginReferenceInput{
			PluginID:    req.PluginID,
			PluginName:  req.PluginName,
			SourceType:  req.SourceType,
			SourceValue: req.SourceValue,
			Version:     req.Version,
			Required:    req.Required,
		})
		if err != nil {
			return err
		}

		createdAssignment, err := txQueries.CreatePluginAssignment(request.Context(), db.CreatePluginAssignmentParams{
			PluginID:           resolved.plugin.ID,
			ServerGroupID:      parsedTarget.serverGroupID,
			PersistentServerID: parsedTarget.persistentServerID,
			Version:            resolved.version,
			Required:           resolved.required,
		})
		if err != nil {
			if isUniqueViolation(err) {
				return conflictOperationError("Plugin is already assigned to this target")
			}
			return internalOperationError(err, "Failed to create plugin assignment")
		}

		assignment = createdAssignment
		plugin = resolved.plugin
		if resolved.created {
			if err := s.recordPluginWriteAuditEvent(request.Context(), txQueries, audit.ActionPluginsCreate, nil, &plugin); err != nil {
				return err
			}
		}
		draft := pluginAssignmentWriteAuditDraft(audit.ActionPluginAssignmentsCreate, nil, &assignment, plugin.Name)
		return s.recordAuditEvent(request.Context(), txQueries, draft)
	})
	if err != nil {
		if !s.respondWithOperationError(writer, err) {
			respondWithInternalError(writer, err, "Failed to create plugin assignment")
		}
		return
	}

	response := s.convertPluginAssignmentToResponse(assignment, plugin)

	respondWithJSON(writer, http.StatusCreated, response)
}

// handleUpdatePluginAssignment godoc
// @Summary Update a plugin assignment
// @Description Update the plugin metadata for an existing assignment without deleting it first
// @Tags plugin-assignments
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param assignment_id query string true "Plugin Assignment ID"
// @Param request body models.UpdatePluginAssignmentRequest true "Plugin assignment update details"
// @Success 200 {object} models.PluginAssignmentResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_plugin_assignment
// @Router /v0/plugin-assignments [put]
func (s *HTTPNetworkScopedRequest) handleUpdatePluginAssignment(writer http.ResponseWriter, request *http.Request) {
	assignmentUUID, ok := getRequiredUUIDParam(writer, request, "assignment_id")
	if !ok {
		return
	}

	var req models.UpdatePluginAssignmentRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	var assignment db.PluginAssignment
	var plugin db.Plugin
	err := s.withNetworkTransaction(request.Context(), func(txQueries dbscope.NetworkQueries) error {
		existingAssignment, err := txQueries.GetPluginAssignment(request.Context(), assignmentUUID)
		if err != nil {
			return scopedLookupOperationError(err, "Plugin assignment not found", "Failed to retrieve plugin assignment")
		}

		target, err := pluginTargetFromAssignment(existingAssignment)
		if err != nil {
			return err
		}
		if err := s.lockPluginTargets(request.Context(), txQueries, []pluginInstallationTarget{target}); err != nil {
			return err
		}
		// Lock the row so the audit event compares against what is replaced.
		lockedAssignment, err := txQueries.GetPluginAssignmentForUpdate(request.Context(), assignmentUUID)
		if err != nil {
			return scopedLookupOperationError(err, "Plugin assignment not found", "Failed to retrieve plugin assignment")
		}

		resolved, err := s.resolvePluginReferenceInput(request.Context(), txQueries, req.PluginReferenceInput)
		if err != nil {
			return err
		}

		updatedAssignment, err := txQueries.UpdatePluginAssignment(request.Context(), db.UpdatePluginAssignmentByNetworkParams{
			ID:       assignmentUUID,
			PluginID: resolved.plugin.ID,
			Version:  resolved.version,
			Required: resolved.required,
		})
		if err != nil {
			if isNoRows(err) {
				return scopedLookupOperationError(err, "Plugin assignment not found", "Failed to update plugin assignment")
			}
			if isUniqueViolation(err) {
				return conflictOperationError("Plugin is already assigned to this target")
			}
			return internalOperationError(err, "Failed to update plugin assignment")
		}

		assignment = updatedAssignment
		plugin = resolved.plugin
		if resolved.created {
			if err := s.recordPluginWriteAuditEvent(request.Context(), txQueries, audit.ActionPluginsCreate, nil, &plugin); err != nil {
				return err
			}
		}
		draft := pluginAssignmentWriteAuditDraft(audit.ActionPluginAssignmentsUpdate, &lockedAssignment, &assignment, plugin.Name)
		return s.recordAuditEvent(request.Context(), txQueries, draft)
	})
	if err != nil {
		if !s.respondWithOperationError(writer, err) {
			respondWithInternalError(writer, err, "Failed to update plugin assignment")
		}
		return
	}

	respondWithJSON(writer, http.StatusOK, s.convertPluginAssignmentToResponse(assignment, plugin))
}

// handleListPluginAssignments godoc
// @Summary List plugin assignments
// @Description Get a list of plugin assignments for a network, optionally filtered by server group or persistent server
// @Tags plugin-assignments
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string false "Filter by Server Group ID"
// @Param persistent_server_id query string false "Filter by Persistent Server ID"
// @Success 200 {object} models.ListPluginAssignmentsResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_plugin_assignments
// @Router /v0/plugin-assignments [get]
func (s *HTTPNetworkScopedRequest) handleListPluginAssignments(writer http.ResponseWriter, request *http.Request) {

	serverGroupID := request.URL.Query().Get("server_group_id")
	persistentServerID := request.URL.Query().Get("persistent_server_id")

	var assignmentList []models.PluginAssignmentResponse

	switch {
	case serverGroupID != "":
		serverGroupUUID, ok := getOptionalUUIDParam(writer, request, "server_group_id")
		if !ok {
			return
		}

		assignments, err := s.queries.GetPluginAssignmentsForServerGroup(request.Context(), serverGroupUUID)
		if err != nil {
			respondWithInternalError(writer, err, "Failed to retrieve plugin assignments")
			return
		}

		for _, assignment := range assignments {
			assignmentList = append(assignmentList, s.convertPluginAssignmentRowToResponseByNetwork(assignment))
		}
	case persistentServerID != "":
		persistentServerUUID, ok := getOptionalUUIDParam(writer, request, "persistent_server_id")
		if !ok {
			return
		}

		assignments, err := s.queries.GetPluginAssignmentsForPersistentServer(request.Context(), persistentServerUUID)
		if err != nil {
			respondWithInternalError(writer, err, "Failed to retrieve plugin assignments")
			return
		}

		for _, assignment := range assignments {
			assignmentList = append(assignmentList, s.convertPluginAssignmentRowToResponseFromPersistentByNetwork(assignment))
		}
	default:
		assignments, err := s.queries.ListPluginAssignmentsWithDetails(request.Context())
		if err != nil {
			respondWithInternalError(writer, err, "Failed to retrieve plugin assignments")
			return
		}

		for _, assignment := range assignments {
			assignmentList = append(assignmentList, s.convertPluginAssignmentRowToResponseFromNetwork(assignment))
		}
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		count := len(assignmentList)
		event.ResultCount = &count
	}

	response := models.ListPluginAssignmentsResponse{
		PluginAssignments: assignmentList,
		Count:             len(assignmentList),
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleBulkCreatePluginAssignments godoc
// @Summary Bulk create plugin assignments
// @Description Assign one or more plugins to multiple server groups and persistent servers atomically
// @Tags plugin-assignments
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.BulkCreatePluginAssignmentsRequest true "Plugin assignment details"
// @Success 201 {object} models.BulkCreatePluginAssignmentsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID bulk_create_plugin_assignments
// @Router /v0/plugin-assignments/bulk-create [post]
func (s *HTTPNetworkScopedRequest) handleBulkCreatePluginAssignments(writer http.ResponseWriter, request *http.Request) {
	var req models.BulkCreatePluginAssignmentsRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if len(req.Plugins) == 0 {
		respondWithError(writer, http.StatusBadRequest, "plugins must not be empty")
		return
	}

	targets, ok := s.parsePluginInstallationTargets(request.Context(), writer, req.ServerGroupIDs, req.PersistentServerIDs, true)
	if !ok {
		return
	}

	var counts pluginInstallationCounts
	err := s.withNetworkTransaction(request.Context(), func(txQueries dbscope.NetworkQueries) error {
		if err := s.lockPluginTargets(request.Context(), txQueries, targets); err != nil {
			return err
		}

		result, err := s.ensurePluginReferencesForTargets(request.Context(), txQueries, targets, req.Plugins)
		if err != nil {
			return err
		}
		counts = result
		return s.recordPluginInstallationAuditEvents(request.Context(), txQueries, counts)
	})
	if err != nil {
		if !s.respondWithOperationError(writer, err) {
			respondWithInternalError(writer, err, "Failed to create plugin assignments")
		}
		return
	}

	respondWithJSON(writer, http.StatusCreated, models.BulkCreatePluginAssignmentsResponse{
		TargetCount:              len(targets),
		CreatedPluginAssignments: counts.created,
		SkippedPluginAssignments: counts.skipped,
		Message:                  "Plugin assignments created successfully",
	})
}

// handleDeletePluginAssignment godoc
// @Summary Delete a plugin assignment
// @Description Delete an existing plugin assignment
// @Tags plugin-assignments
// @Param X-Network-ID header string true "Network ID"
// @Param assignment_id query string true "Plugin Assignment ID"
// @Success 200 {object} models.DeletePluginAssignmentResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_plugin_assignment
// @Router /v0/plugin-assignments [delete]
func (s *HTTPNetworkScopedRequest) handleDeletePluginAssignment(writer http.ResponseWriter, request *http.Request) {

	assignmentUUID, ok := getRequiredUUIDParam(writer, request, "assignment_id")
	if !ok {
		return
	}
	assignmentID := assignmentUUID.String()

	err := s.withNetworkTransaction(request.Context(), func(txQueries dbscope.NetworkQueries) error {
		assignment, err := txQueries.GetPluginAssignment(request.Context(), assignmentUUID)
		if err != nil {
			return scopedLookupOperationError(err, "Plugin assignment not found", "Failed to retrieve plugin assignment")
		}
		target, err := pluginTargetFromAssignment(assignment)
		if err != nil {
			return err
		}
		if err := s.lockPluginTargets(request.Context(), txQueries, []pluginInstallationTarget{target}); err != nil {
			return err
		}
		// Lock the row so the audit event records what is deleted.
		locked, err := txQueries.GetPluginAssignmentForUpdate(request.Context(), assignmentUUID)
		if err != nil {
			return scopedLookupOperationError(err, "Plugin assignment not found", "Failed to retrieve plugin assignment")
		}
		if err := txQueries.DeletePluginAssignment(request.Context(), assignmentUUID); err != nil {
			return internalOperationError(err, "Failed to delete plugin assignment")
		}
		return s.recordDeletedPluginAssignmentsAuditEvents(request.Context(), txQueries, []db.PluginAssignment{locked})
	})
	if err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to delete plugin assignment")
		return
	}

	response := models.DeletePluginAssignmentResponse{
		AssignmentID: assignmentID,
		Message:      "Plugin assignment deleted successfully",
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleBulkDeletePluginAssignments godoc
// @Summary Bulk delete plugin assignments
// @Description Delete multiple plugin assignments in one request
// @Tags plugin-assignments
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.BulkDeletePluginAssignmentsRequest true "Plugin assignment IDs"
// @Success 200 {object} models.BulkDeletePluginAssignmentsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID bulk_delete_plugin_assignments
// @Router /v0/plugin-assignments/bulk-delete [post]
func (s *HTTPNetworkScopedRequest) handleBulkDeletePluginAssignments(writer http.ResponseWriter, request *http.Request) {
	var req models.BulkDeletePluginAssignmentsRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if len(req.AssignmentIDs) == 0 {
		respondWithError(writer, http.StatusBadRequest, "assignment_ids must not be empty")
		return
	}

	assignmentIDs := make([]pgtype.UUID, 0, len(req.AssignmentIDs))
	for _, assignmentID := range req.AssignmentIDs {
		assignmentUUID := pgtype.UUID{}
		if err := assignmentUUID.Scan(assignmentID); err != nil {
			respondWithError(writer, http.StatusBadRequest, "Invalid assignment ID format")
			return
		}
		assignmentIDs = append(assignmentIDs, assignmentUUID)
	}

	var deletedCount int
	err := s.withNetworkTransaction(request.Context(), func(txQueries dbscope.NetworkQueries) error {
		targets := make([]pluginInstallationTarget, 0, len(assignmentIDs))
		existingAssignmentIDs := make([]pgtype.UUID, 0, len(assignmentIDs))
		for _, assignmentID := range assignmentIDs {
			assignment, err := txQueries.GetPluginAssignment(request.Context(), assignmentID)
			if err != nil {
				if isNoRows(err) {
					continue
				}
				return internalOperationError(err, "Failed to retrieve plugin assignment")
			}
			target, err := pluginTargetFromAssignment(assignment)
			if err != nil {
				return err
			}
			targets = append(targets, target)
			existingAssignmentIDs = append(existingAssignmentIDs, assignmentID)
		}

		if err := s.lockPluginTargets(request.Context(), txQueries, targets); err != nil {
			return err
		}

		deleted, err := txQueries.BulkDeletePluginAssignments(request.Context(), existingAssignmentIDs)
		if err != nil {
			return internalOperationError(err, "Failed to bulk delete plugin assignments")
		}
		deletedCount = len(deleted)
		return s.recordDeletedPluginAssignmentsAuditEvents(request.Context(), txQueries, deleted)
	})
	if err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to bulk delete plugin assignments")
		return
	}

	respondWithJSON(writer, http.StatusOK, models.BulkDeletePluginAssignmentsResponse{
		DeletedCount: deletedCount,
		Message:      "Plugin assignments deleted successfully",
	})
}

func (s *HTTPNetworkScopedRequest) convertPluginAssignmentToResponse(assignment db.PluginAssignment, plugin db.Plugin) models.PluginAssignmentResponse {
	return models.PluginAssignmentResponse{
		ID:                 assignment.ID.String(),
		McNetworkID:        assignment.McNetworkID.String(),
		PluginID:           assignment.PluginID.String(),
		PluginName:         plugin.Name,
		SourceType:         plugin.SourceType,
		SourceValue:        plugin.SourceValue,
		Version:            pgutil.TextPtr(assignment.Version),
		Required:           assignment.Required,
		ServerGroupID:      pgutil.UUIDPtr(assignment.ServerGroupID),
		PersistentServerID: pgutil.UUIDPtr(assignment.PersistentServerID),
		CreatedAt:          formatTimestamptz(assignment.CreatedAt),
		UpdatedAt:          formatTimestamptz(assignment.UpdatedAt),
	}
}

func (s *HTTPNetworkScopedRequest) convertPluginAssignmentRowToResponseFromNetwork(row db.ListPluginAssignmentsWithDetailsForNetworkRow) models.PluginAssignmentResponse {
	return models.PluginAssignmentResponse{
		ID:                 row.ID.String(),
		McNetworkID:        row.McNetworkID.String(),
		PluginID:           row.PluginID.String(),
		PluginName:         row.PluginName,
		SourceType:         row.SourceType,
		SourceValue:        row.SourceValue,
		Version:            pgutil.TextPtr(row.Version),
		Required:           row.Required,
		ServerGroupID:      pgutil.UUIDPtr(row.ServerGroupID),
		PersistentServerID: pgutil.UUIDPtr(row.PersistentServerID),
		CreatedAt:          formatTimestamptz(row.CreatedAt),
		UpdatedAt:          formatTimestamptz(row.UpdatedAt),
	}
}

func (s *HTTPNetworkScopedRequest) convertPluginAssignmentRowToResponseByNetwork(row db.GetPluginAssignmentsWithPluginDetailsForServerGroupByNetworkRow) models.PluginAssignmentResponse {
	return models.PluginAssignmentResponse{
		ID:                 row.ID.String(),
		McNetworkID:        row.McNetworkID.String(),
		PluginID:           row.PluginID.String(),
		PluginName:         row.PluginName,
		SourceType:         row.SourceType,
		SourceValue:        row.SourceValue,
		Version:            pgutil.TextPtr(row.Version),
		Required:           row.Required,
		ServerGroupID:      pgutil.UUIDPtr(row.ServerGroupID),
		PersistentServerID: pgutil.UUIDPtr(row.PersistentServerID),
		CreatedAt:          formatTimestamptz(row.CreatedAt),
		UpdatedAt:          formatTimestamptz(row.UpdatedAt),
	}
}

func (s *HTTPNetworkScopedRequest) convertPluginAssignmentRowToResponseFromPersistentByNetwork(row db.GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetworkRow) models.PluginAssignmentResponse {
	return models.PluginAssignmentResponse{
		ID:                 row.ID.String(),
		McNetworkID:        row.McNetworkID.String(),
		PluginID:           row.PluginID.String(),
		PluginName:         row.PluginName,
		SourceType:         row.SourceType,
		SourceValue:        row.SourceValue,
		Version:            pgutil.TextPtr(row.Version),
		Required:           row.Required,
		ServerGroupID:      pgutil.UUIDPtr(row.ServerGroupID),
		PersistentServerID: pgutil.UUIDPtr(row.PersistentServerID),
		CreatedAt:          formatTimestamptz(row.CreatedAt),
		UpdatedAt:          formatTimestamptz(row.UpdatedAt),
	}
}
