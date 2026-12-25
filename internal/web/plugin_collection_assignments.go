package web

import (
	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/pgutil"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
)

// handleCreatePluginCollectionAssignment godoc
// @Summary Install a plugin collection on a target
// @Description Install a plugin collection on a server group or persistent server and materialize normal plugin assignments
// @Tags plugin-collection-assignments
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.CreatePluginCollectionAssignmentRequest true "Plugin collection assignment details"
// @Success 201 {object} models.CreatePluginCollectionAssignmentResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID create_plugin_collection_assignment
// @Router /v0/plugin-collection-assignments [post]
func (s *HTTPNetworkScopedRequest) handleCreatePluginCollectionAssignment(writer http.ResponseWriter, request *http.Request) {
	var req models.CreatePluginCollectionAssignmentRequest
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

	parsedTarget, ok := s.parseSinglePluginTarget(
		request.Context(),
		writer,
		req.ServerGroupID,
		req.PersistentServerID,
		"Cannot install to both server_group_id and persistent_server_id",
	)
	if !ok {
		return
	}

	var createdAssignment db.PluginCollectionAssignment
	var counts pluginInstallationCounts
	err := s.withNetworkTransaction(request.Context(), func(txQueries dbscope.NetworkQueries) error {
		result, err := s.installPluginCollectionOnTarget(request.Context(), txQueries, pluginCollectionUUID, parsedTarget.target)
		if err != nil {
			return err
		}
		createdAssignment = result.assignment
		counts = result.counts
		return s.recordCollectionInstallationAuditEvents(request.Context(), txQueries, pluginCollection.Name,
			[]db.PluginCollectionAssignment{createdAssignment}, counts)
	})
	if err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to install plugin collection")
		return
	}

	response := models.CreatePluginCollectionAssignmentResponse{
		PluginCollectionAssignmentResponse: s.convertPluginCollectionAssignmentToResponse(createdAssignment, pluginCollection.Name),
		CreatedPluginAssignments:           counts.created,
		SkippedPluginAssignments:           counts.skipped,
	}
	respondWithJSON(writer, http.StatusCreated, response)
}

// handleBulkCreatePluginCollectionAssignments godoc
// @Summary Bulk install a plugin collection on targets
// @Description Install a plugin collection on multiple server groups and persistent servers atomically
// @Tags plugin-collection-assignments
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.BulkCreatePluginCollectionAssignmentsRequest true "Plugin collection assignment details"
// @Success 201 {object} models.BulkCreatePluginCollectionAssignmentsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID bulk_create_plugin_collection_assignments
// @Router /v0/plugin-collection-assignments/bulk-create [post]
func (s *HTTPNetworkScopedRequest) handleBulkCreatePluginCollectionAssignments(writer http.ResponseWriter, request *http.Request) {
	var req models.BulkCreatePluginCollectionAssignmentsRequest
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

	targets, ok := s.parsePluginInstallationTargets(request.Context(), writer, req.ServerGroupIDs, req.PersistentServerIDs, true)
	if !ok {
		return
	}

	var counts pluginCollectionBulkInstallationCounts
	err := s.withNetworkTransaction(request.Context(), func(txQueries dbscope.NetworkQueries) error {
		result, err := s.installPluginCollectionOnTargets(request.Context(), txQueries, pluginCollectionUUID, targets)
		if err != nil {
			return err
		}
		counts = result
		return s.recordCollectionInstallationAuditEvents(request.Context(), txQueries, pluginCollection.Name,
			counts.collectionAssignments.createdAssignments, counts.pluginAssignments)
	})
	if err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to install plugin collection")
		return
	}

	respondWithJSON(writer, http.StatusCreated, models.BulkCreatePluginCollectionAssignmentsResponse{
		PluginCollectionID:           pluginCollectionUUID.String(),
		TargetCount:                  len(targets),
		CreatedCollectionAssignments: counts.collectionAssignments.created,
		SkippedCollectionAssignments: counts.collectionAssignments.skipped,
		CreatedPluginAssignments:     counts.pluginAssignments.created,
		SkippedPluginAssignments:     counts.pluginAssignments.skipped,
		Message:                      "Plugin collection installed successfully",
	})
}

// handleReapplyPluginCollectionAssignments godoc
// @Summary Reapply plugin collection assignments
// @Description Materialize missing plugin assignments from existing plugin collection assignments
// @Tags plugin-collection-assignments
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.ReapplyPluginCollectionAssignmentsRequest true "Plugin collection reapply filters"
// @Success 200 {object} models.ReapplyPluginCollectionAssignmentsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID reapply_plugin_collection_assignments
// @Router /v0/plugin-collection-assignments/reapply [post]
func (s *HTTPNetworkScopedRequest) handleReapplyPluginCollectionAssignments(writer http.ResponseWriter, request *http.Request) {
	var req models.ReapplyPluginCollectionAssignmentsRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	var collectionFilter pgtype.UUID
	hasCollectionFilter := req.PluginCollectionID != nil
	if hasCollectionFilter {
		if err := collectionFilter.Scan(*req.PluginCollectionID); err != nil {
			respondWithError(writer, http.StatusBadRequest, "Invalid plugin collection ID format")
			return
		}
		if _, ok := s.loadPluginCollectionForNetwork(request.Context(), writer, collectionFilter); !ok {
			return
		}
	}

	targetFilters, ok := s.parsePluginInstallationTargets(request.Context(), writer, req.ServerGroupIDs, req.PersistentServerIDs, false)
	if !ok {
		return
	}
	targetFilterSet := pluginTargetSet(targetFilters)

	var reappliedCount int
	var counts pluginInstallationCounts
	err := s.withNetworkTransaction(request.Context(), func(txQueries dbscope.NetworkQueries) error {
		rows, err := txQueries.ListPluginCollectionAssignments(request.Context())
		if err != nil {
			return internalOperationError(err, "Failed to retrieve plugin collection assignments")
		}

		assignments, err := filterPluginCollectionAssignments(rows, hasCollectionFilter, collectionFilter, targetFilterSet)
		if err != nil {
			return err
		}

		result, changed, err := s.reapplyPluginCollectionAssignments(request.Context(), txQueries, assignments)
		if err != nil {
			return err
		}
		reappliedCount = len(assignments)
		counts = result
		// Only collection assignments the reapply added to record an event.
		drafts := make([]audit.Draft, 0, len(changed))
		for _, assignment := range changed {
			drafts = append(drafts, pluginCollectionAssignmentAuditDraft(audit.ActionPluginAssignmentsReapplyCollection,
				collectionAssignmentFromRef(assignment), assignment.collectionName))
		}
		return s.recordAuditEvents(request.Context(), txQueries, append(drafts, pluginInstallationAuditDrafts(counts)...))
	})
	if err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to reapply plugin collection assignments")
		return
	}

	respondWithJSON(writer, http.StatusOK, models.ReapplyPluginCollectionAssignmentsResponse{
		ReappliedCollectionAssignments: reappliedCount,
		CreatedPluginAssignments:       counts.created,
		SkippedPluginAssignments:       counts.skipped,
		Message:                        "Plugin collection assignments reapplied successfully",
	})
}

// handleListPluginCollectionAssignments godoc
// @Summary List plugin collection installations
// @Description Get plugin collection installations for a network, optionally filtered by target
// @Tags plugin-collection-assignments
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string false "Filter by Server Group ID"
// @Param persistent_server_id query string false "Filter by Persistent Server ID"
// @Success 200 {object} models.ListPluginCollectionAssignmentsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_plugin_collection_assignments
// @Router /v0/plugin-collection-assignments [get]
func (s *HTTPNetworkScopedRequest) handleListPluginCollectionAssignments(writer http.ResponseWriter, request *http.Request) {
	serverGroupID := request.URL.Query().Get("server_group_id")
	persistentServerID := request.URL.Query().Get("persistent_server_id")

	responseItems := make([]models.PluginCollectionAssignmentResponse, 0)
	switch {
	case serverGroupID != "":
		serverGroupUUID, ok := getRequiredUUIDParam(writer, request, "server_group_id")
		if !ok {
			return
		}
		assignments, err := s.queries.GetPluginCollectionAssignmentsForServerGroup(request.Context(), serverGroupUUID)
		if err != nil {
			respondWithInternalError(writer, err, "Failed to retrieve plugin collection assignments")
			return
		}
		for _, assignment := range assignments {
			responseItems = append(responseItems, s.convertPluginCollectionAssignmentRowForServerGroup(assignment))
		}
	case persistentServerID != "":
		persistentServerUUID, ok := getRequiredUUIDParam(writer, request, "persistent_server_id")
		if !ok {
			return
		}
		assignments, err := s.queries.GetPluginCollectionAssignmentsForPersistentServer(request.Context(), persistentServerUUID)
		if err != nil {
			respondWithInternalError(writer, err, "Failed to retrieve plugin collection assignments")
			return
		}
		for _, assignment := range assignments {
			responseItems = append(responseItems, s.convertPluginCollectionAssignmentRowForPersistentServer(assignment))
		}
	default:
		assignments, err := s.queries.ListPluginCollectionAssignments(request.Context())
		if err != nil {
			respondWithInternalError(writer, err, "Failed to retrieve plugin collection assignments")
			return
		}
		for _, assignment := range assignments {
			responseItems = append(responseItems, s.convertPluginCollectionAssignmentRowFromNetwork(assignment))
		}
	}

	respondWithJSON(writer, http.StatusOK, models.ListPluginCollectionAssignmentsResponse{
		PluginCollectionAssignments: responseItems,
		Count:                       len(responseItems),
	})
}

// handleDeletePluginCollectionAssignment godoc
// @Summary Delete a plugin collection installation
// @Description Delete a plugin collection installation without deleting the normal plugin assignments created from it
// @Tags plugin-collection-assignments
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param assignment_id query string true "Plugin Collection Assignment ID"
// @Success 200 {object} models.DeletePluginCollectionAssignmentResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_plugin_collection_assignment
// @Router /v0/plugin-collection-assignments [delete]
func (s *HTTPNetworkScopedRequest) handleDeletePluginCollectionAssignment(writer http.ResponseWriter, request *http.Request) {
	assignmentUUID, ok := getRequiredUUIDParam(writer, request, "assignment_id")
	if !ok {
		return
	}

	err := s.withNetworkTransaction(request.Context(), func(txQueries dbscope.NetworkQueries) error {
		assignment, err := txQueries.GetPluginCollectionAssignment(request.Context(), assignmentUUID)
		if err != nil {
			return scopedLookupOperationError(err, "Plugin collection assignment not found", "Failed to retrieve plugin collection assignment")
		}
		target, err := pluginTargetFromCollectionAssignment(assignment)
		if err != nil {
			return err
		}
		if err := s.lockPluginTargets(request.Context(), txQueries, []pluginInstallationTarget{target}); err != nil {
			return err
		}
		// Lock the row so the audit event records what is deleted.
		locked, err := txQueries.GetPluginCollectionAssignmentForUpdate(request.Context(), assignmentUUID)
		if err != nil {
			return scopedLookupOperationError(err, "Plugin collection assignment not found", "Failed to retrieve plugin collection assignment")
		}
		collection, err := txQueries.GetPluginCollection(request.Context(), locked.PluginCollectionID)
		if err != nil {
			return internalOperationError(err, "Failed to retrieve plugin collection")
		}
		if err := txQueries.DeletePluginCollectionAssignment(request.Context(), assignmentUUID); err != nil {
			return internalOperationError(err, "Failed to delete plugin collection assignment")
		}
		draft := pluginCollectionAssignmentAuditDraft(audit.ActionPluginAssignmentsUninstallCollection, locked, collection.Name)
		return s.recordAuditEvent(request.Context(), txQueries, draft)
	})
	if err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to delete plugin collection assignment")
		return
	}

	respondWithJSON(writer, http.StatusOK, models.DeletePluginCollectionAssignmentResponse{
		AssignmentID: assignmentUUID.String(),
		Message:      "Plugin collection assignment deleted successfully",
	})
}

func (s *HTTPNetworkScopedRequest) convertPluginCollectionAssignmentToResponse(item db.PluginCollectionAssignment, collectionName string) models.PluginCollectionAssignmentResponse {
	return models.PluginCollectionAssignmentResponse{
		ID:                   item.ID.String(),
		McNetworkID:          item.McNetworkID.String(),
		PluginCollectionID:   item.PluginCollectionID.String(),
		PluginCollectionName: collectionName,
		ServerGroupID:        pgutil.UUIDPtr(item.ServerGroupID),
		PersistentServerID:   pgutil.UUIDPtr(item.PersistentServerID),
		CreatedAt:            formatTimestamptz(item.CreatedAt),
		UpdatedAt:            formatTimestamptz(item.UpdatedAt),
	}
}

func (s *HTTPNetworkScopedRequest) convertPluginCollectionAssignmentRowFromNetwork(item db.ListPluginCollectionAssignmentsWithDetailsForNetworkRow) models.PluginCollectionAssignmentResponse {
	return models.PluginCollectionAssignmentResponse{
		ID:                   item.ID.String(),
		McNetworkID:          item.McNetworkID.String(),
		PluginCollectionID:   item.PluginCollectionID.String(),
		PluginCollectionName: item.PluginCollectionName,
		ServerGroupID:        pgutil.UUIDPtr(item.ServerGroupID),
		PersistentServerID:   pgutil.UUIDPtr(item.PersistentServerID),
		CreatedAt:            formatTimestamptz(item.CreatedAt),
		UpdatedAt:            formatTimestamptz(item.UpdatedAt),
	}
}

func (s *HTTPNetworkScopedRequest) convertPluginCollectionAssignmentRowForServerGroup(item db.GetPluginCollectionAssignmentsForServerGroupByNetworkRow) models.PluginCollectionAssignmentResponse {
	return models.PluginCollectionAssignmentResponse{
		ID:                   item.ID.String(),
		McNetworkID:          item.McNetworkID.String(),
		PluginCollectionID:   item.PluginCollectionID.String(),
		PluginCollectionName: item.PluginCollectionName,
		ServerGroupID:        pgutil.UUIDPtr(item.ServerGroupID),
		PersistentServerID:   pgutil.UUIDPtr(item.PersistentServerID),
		CreatedAt:            formatTimestamptz(item.CreatedAt),
		UpdatedAt:            formatTimestamptz(item.UpdatedAt),
	}
}

func (s *HTTPNetworkScopedRequest) convertPluginCollectionAssignmentRowForPersistentServer(item db.GetPluginCollectionAssignmentsForPersistentServerByNetworkRow) models.PluginCollectionAssignmentResponse {
	return models.PluginCollectionAssignmentResponse{
		ID:                   item.ID.String(),
		McNetworkID:          item.McNetworkID.String(),
		PluginCollectionID:   item.PluginCollectionID.String(),
		PluginCollectionName: item.PluginCollectionName,
		ServerGroupID:        pgutil.UUIDPtr(item.ServerGroupID),
		PersistentServerID:   pgutil.UUIDPtr(item.PersistentServerID),
		CreatedAt:            formatTimestamptz(item.CreatedAt),
		UpdatedAt:            formatTimestamptz(item.UpdatedAt),
	}
}
