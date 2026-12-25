package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5/pgtype"
)

// handleCreateServerGroup godoc
// @Summary Create a new server group
// @Description Create a new server group for a network
// @Tags server-groups
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.CreateServerGroupRequest true "Server group details"
// @Success 201 {object} models.CreateServerGroupResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID create_server_group
// @Router /v0/server-groups [post]
func (s *HTTPNetworkScopedRequest) handleCreateServerGroup(writer http.ResponseWriter, request *http.Request) {

	var req models.CreateServerGroupRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	writePayload, ok := s.buildServerGroupWritePayload(request.Context(), writer, serverGroupCreateWriteInput(req))
	if !ok {
		return
	}

	var serverGroup db.ServerGroup
	err := s.withNetworkTransaction(request.Context(), func(txQueries dbscope.NetworkQueries) error {
		if err := ensureServerGroupNameAvailable(request.Context(), txQueries, writePayload.Name, pgtype.UUID{}); err != nil {
			return err
		}

		createdServerGroup, err := txQueries.CreateServerGroup(request.Context(), db.CreateServerGroupParams{
			Name:               writePayload.Name,
			Type:               writePayload.Type,
			MinMemory:          writePayload.MinMemory,
			MaxMemory:          writePayload.MaxMemory,
			MaxPlayers:         writePayload.MaxPlayers,
			Priority:           writePayload.Priority,
			Tags:               writePayload.Tags,
			Properties:         writePayload.Properties,
			DeploymentStrategy: writePayload.DeploymentStrategy,
			DeploymentConfig:   writePayload.DeploymentConfig,
			ScalingConfig:      writePayload.ScalingConfig,
			WorkflowsConfig:    writePayload.WorkflowsConfig,
			SourceType:         writePayload.SourceType,
			BlueprintID:        writePayload.BlueprintID,
			Image:              writePayload.Image,
			Active:             writePayload.Active,
		})
		if err != nil {
			return err
		}
		serverGroup = createdServerGroup

		if err := s.installPluginsOnNewServerGroup(request.Context(), txQueries, serverGroup.ID, req.Plugins, req.PluginCollectionIDs); err != nil {
			return err
		}

		return s.recordServerGroupWriteAuditEvent(request.Context(), txQueries, audit.ActionServerGroupsCreate, nil, &serverGroup)
	})
	if err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		if s.respondWithServerNameConflict(writer, err, serverGroupNameResource) {
			return
		}
		respondWithInternalError(writer, err, "Failed to create server group")
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = serverGroup.ID.String()
	}

	response, err := s.convertServerGroupToResponse(serverGroup)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to decode server group")
		return
	}

	config, err := s.convertServerGroupToProtoConfig(serverGroup)
	if err == nil {
		s.publisher.ServerGroupCreated(s.networkID, serverGroup.ID.String(), config)
	}

	respondWithJSON(writer, http.StatusCreated, response)
}

// handleUpdateServerGroup godoc
// @Summary Update a server group
// @Description Update an existing server group
// @Tags server-groups
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string true "Server Group ID"
// @Param request body models.UpdateServerGroupRequest true "Server group details"
// @Success 200 {object} models.UpdateServerGroupResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_server_group
// @Router /v0/server-groups [put]
func (s *HTTPNetworkScopedRequest) handleUpdateServerGroup(writer http.ResponseWriter, request *http.Request) {

	var req models.UpdateServerGroupRequest
	if !readJSONBodyAllowUnknownFields(writer, request, &req) {
		return
	}

	// Validate network credentials from headers

	serverGroupUUID, ok := getRequiredUUIDParam(writer, request, "server_group_id")
	if !ok {
		return
	}
	serverGroupID := serverGroupUUID.String()

	existingServerGroup, ok := s.loadServerGroupForNetwork(request.Context(), writer, serverGroupUUID)
	if !ok {
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = serverGroupID
	}

	writePayload, ok := s.buildServerGroupWritePayload(
		request.Context(),
		writer,
		serverGroupUpdateWriteInput(req, existingServerGroup.Name),
	)
	if !ok {
		return
	}

	var serverGroup db.ServerGroup
	serverGroup, err := s.executeServerGroupUpdate(request.Context(), serverGroupUUID, *writePayload)
	if err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		if isNoRows(err) {
			respondWithError(writer, http.StatusNotFound, "Server group not found")
			return
		}
		if s.respondWithServerNameConflict(writer, err, serverGroupNameResource) {
			return
		}
		respondWithInternalError(writer, err, "Failed to update server group")
		return
	}

	response, err := s.convertServerGroupToUpdateResponse(serverGroup)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to decode server group")
		return
	}

	config, err := s.convertServerGroupToProtoConfig(serverGroup)
	if err == nil {
		s.publisher.ServerGroupUpdated(s.networkID, serverGroup.ID.String(), config)
	}

	respondWithJSON(writer, http.StatusOK, response)
}

func (s *HTTPNetworkScopedRequest) executeServerGroupUpdate(
	ctx context.Context,
	serverGroupID pgtype.UUID,
	payload serverGroupWritePayload,
) (db.ServerGroup, error) {
	var serverGroup db.ServerGroup
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		existing, err := txQueries.GetServerGroupForUpdate(ctx, serverGroupID)
		if err != nil {
			return err
		}
		if payload.Name != existing.Name {
			if err := ensureServerGroupNameAvailable(ctx, txQueries, payload.Name, serverGroupID); err != nil {
				return err
			}
		}

		updated, err := txQueries.UpdateServerGroup(ctx, db.UpdateServerGroupByNetworkParams{
			ID:                 serverGroupID,
			Name:               payload.Name,
			Type:               payload.Type,
			MinMemory:          payload.MinMemory,
			MaxMemory:          payload.MaxMemory,
			MaxPlayers:         payload.MaxPlayers,
			Priority:           payload.Priority,
			Tags:               payload.Tags,
			Properties:         payload.Properties,
			DeploymentStrategy: payload.DeploymentStrategy,
			DeploymentConfig:   payload.DeploymentConfig,
			ScalingConfig:      payload.ScalingConfig,
			WorkflowsConfig:    payload.WorkflowsConfig,
			SourceType:         payload.SourceType,
			BlueprintID:        payload.BlueprintID,
			Image:              payload.Image,
			Active:             payload.Active,
		})
		if err != nil {
			return err
		}
		serverGroup = updated

		return s.recordServerGroupWriteAuditEvent(ctx, txQueries, audit.ActionServerGroupsUpdate, &existing, &updated)
	})
	return serverGroup, err
}

// handlePatchServerGroup godoc
// @Summary Partially update a server group
// @Description Partially update an existing server group
// @Tags server-groups
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string true "Server Group ID"
// @Param request body models.PatchServerGroupRequest true "Server group fields to update"
// @Success 200 {object} models.UpdateServerGroupResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID patch_server_group
// @Router /v0/server-groups [patch]
func (s *HTTPNetworkScopedRequest) handlePatchServerGroup(writer http.ResponseWriter, request *http.Request) {
	var req models.PatchServerGroupRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	serverGroupUUID, ok := getRequiredUUIDParam(writer, request, "server_group_id")
	if !ok {
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = serverGroupUUID.String()
	}

	serverGroup, err := s.executeServerGroupPatch(request.Context(), serverGroupUUID, req)
	if err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}

		if isNoRows(err) {
			respondWithError(writer, http.StatusNotFound, "Server group not found")
			return
		}
		if s.respondWithServerNameConflict(writer, err, serverGroupNameResource) {
			return
		}
		respondWithInternalError(writer, err, "Failed to patch server group")
		return
	}

	response, err := s.convertServerGroupToUpdateResponse(serverGroup)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to decode server group")
		return
	}

	config, err := s.convertServerGroupToProtoConfig(serverGroup)
	if err == nil {
		s.publisher.ServerGroupUpdated(s.networkID, serverGroup.ID.String(), config)
	}

	respondWithJSON(writer, http.StatusOK, response)
}

func (s *HTTPNetworkScopedRequest) executeServerGroupPatch(
	ctx context.Context,
	serverGroupID pgtype.UUID,
	req models.PatchServerGroupRequest,
) (db.ServerGroup, error) {
	var updated db.ServerGroup
	err := s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		// Build the merged payload only after locking the latest committed row.
		existing, err := queries.GetServerGroupForUpdate(ctx, serverGroupID)
		if err != nil {
			return scopedLookupOperationError(err, "Server group not found", "Failed to retrieve server group")
		}
		decision, err := buildServerGroupPatchDecision(existing, req)
		if err != nil {
			return err
		}
		if decision.blueprintIDToLoad.Valid {
			if _, err := queries.GetBlueprint(ctx, decision.blueprintIDToLoad); err != nil {
				return scopedLookupOperationError(err, "Blueprint not found", "Failed to retrieve blueprint")
			}
		}
		payload, err := decision.complete()
		if err != nil {
			return err
		}
		if payload.Name != existing.Name {
			if err := ensureServerGroupNameAvailable(ctx, queries, payload.Name, serverGroupID); err != nil {
				return err
			}
		}
		updated, err = queries.PatchServerGroup(ctx, db.PatchServerGroupByNetworkParams{
			ID:                 serverGroupID,
			Name:               payload.Name,
			Type:               payload.Type,
			MinMemory:          payload.MinMemory,
			MaxMemory:          payload.MaxMemory,
			MaxPlayers:         payload.MaxPlayers,
			Priority:           payload.Priority,
			Tags:               payload.Tags,
			Properties:         payload.Properties,
			DeploymentStrategy: payload.DeploymentStrategy,
			DeploymentConfig:   payload.DeploymentConfig,
			ScalingConfig:      payload.ScalingConfig,
			WorkflowsConfig:    payload.WorkflowsConfig,
			SourceType:         payload.SourceType,
			BlueprintID:        payload.BlueprintID,
			Image:              payload.Image,
			Active:             payload.Active,
			UpdatedAt:          currentTimestamptz(s.clock),
		})
		if err != nil {
			return err
		}

		return s.recordServerGroupWriteAuditEvent(ctx, queries, audit.ActionServerGroupsUpdate, &existing, &updated)
	})
	return updated, err
}

// handleExecuteServerGroupWorkflow godoc
// @Summary Execute a manual workflow for all running servers in a server group
// @Description Execute a configured manual workflow for all eligible servers in a server group
// @Tags server-groups
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string true "Server Group ID"
// @Param request body models.ExecuteManualWorkflowRequest true "Manual workflow execution request"
// @Success 200 {object} models.ExecuteServerGroupWorkflowResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID execute_server_group_workflow
// @Router /v0/server-groups/workflows/manual [post]
func (s *HTTPNetworkScopedRequest) handleExecuteServerGroupWorkflow(writer http.ResponseWriter, request *http.Request) {
	serverGroupUUID, ok := getRequiredUUIDParam(writer, request, "server_group_id")
	if !ok {
		return
	}
	serverGroupID := serverGroupUUID.String()

	var req models.ExecuteManualWorkflowRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	req.WorkflowID = strings.TrimSpace(req.WorkflowID)
	if req.WorkflowID == "" {
		respondWithError(writer, http.StatusBadRequest, "workflow_id is required")
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = serverGroupID
	}

	// Record once the request is valid, before any workflow request is
	// dispatched: the event means the request was accepted.
	recordAccepted := func(group db.ServerGroup) error {
		return s.recordAuditEvent(request.Context(), s.queries, serverGroupWorkflowAuditDraft(group, req.WorkflowID))
	}
	result, err := s.manualWorkflowService.ExecuteForServerGroup(request.Context(), s.scope, serverGroupID, req.WorkflowID, recordAccepted)
	if errors.Is(err, errAuditRecordFailed) {
		respondWithInternalError(writer, err, "Failed to execute manual workflow")
		return
	}
	if err != nil {
		status, message := mapManualWorkflowError(err)
		respondWithError(writer, status, message)
		return
	}

	response := models.ExecuteServerGroupWorkflowResponse{
		ServerGroupID:      serverGroupID,
		WorkflowID:         req.WorkflowID,
		TotalServers:       result.TotalServers,
		SucceededServerIDs: result.SucceededServerIDs,
		FailedServers:      mapManualWorkflowFailures(result.FailedServers),
		SkippedServerIDs:   result.SkippedServerIDs,
		Message:            "Manual workflow execution completed",
	}
	respondWithJSON(writer, http.StatusOK, response)
}

// handleListServerGroups godoc
// @Summary List server groups
// @Description Get a list of server groups for a network
// @Tags server-groups
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string false "Filter by server group ID(s), comma-separated"
// @Param name query string false "Filter by exact name(s), comma-separated"
// @Param type query string false "Filter by type(s), comma-separated (SERVER, PROXY)"
// @Param tags query string false "Filter by tag(s), comma-separated; matches any tag"
// @Param active query bool false "Filter by active status (true/false)"
// @Param source_type query string false "Filter by source type(s), comma-separated (blueprint, image)"
// @Param blueprint_id query string false "Filter by blueprint ID(s), comma-separated"
// @Param limit query int false "Maximum number of results (1-500)"
// @Param offset query int false "Number of results to skip; requires limit" default(0)
// @Success 200 {object} models.ListServerGroupsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_server_groups
// @Router /v0/server-groups [get]
func (s *HTTPNetworkScopedRequest) handleListServerGroups(writer http.ResponseWriter, request *http.Request) {

	// Validate network credentials from headers

	filter, err := s.requireListPermission(writer, auth.ResourceServerGroups, auth.ActionRead)
	if err != nil {
		return
	}

	filters, parseErr := parseServerGroupListFilters(request)
	if parseErr != nil {
		respondWithError(writer, http.StatusBadRequest, parseErr.Error())
		return
	}

	allowedIDs, noAccess, planErr := planServerGroupListAccess(*filter)
	if planErr != nil {
		respondWithInternalError(writer, planErr, "Invalid server group permission scope")
		return
	}
	if noAccess {
		empty := models.ListServerGroupsResponse{
			ServerGroups: []models.ServerGroupSummary{},
			Count:        0,
		}
		respondWithJSON(writer, http.StatusOK, empty)
		return
	}

	params := buildServerGroupListParams(filters, filter.AllowAll, allowedIDs)
	serverGroups, err := s.queries.ListServerGroupsWithFilters(request.Context(), params)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve server groups")
		return
	}

	statsMap, err := s.loadServerGroupStats(request.Context(), serverGroupIDs(serverGroups))
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve server group metrics")
		return
	}
	serverGroupList, convertErr := s.convertServerGroupsToSummaries(serverGroups, statsMap)
	if convertErr != nil {
		respondWithInternalError(writer, convertErr, "Failed to decode server group")
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		count := len(serverGroupList)
		event.ResultCount = &count
	}

	response := models.ListServerGroupsResponse{
		ServerGroups: serverGroupList,
		Count:        len(serverGroupList),
	}

	respondWithJSON(writer, http.StatusOK, response)
}

func parseServerGroupPermissionIDs(rawIDs []string) ([]pgtype.UUID, error) {
	return parseUUIDStringList(rawIDs)
}

func planServerGroupListAccess(filter auth.ResourceFilter) ([]pgtype.UUID, bool, error) {
	if filter.AllowAll {
		return nil, false, nil
	}
	allowedIDs, err := parseServerGroupPermissionIDs(filter.AllowedIDs)
	if err != nil {
		return nil, false, err
	}
	return allowedIDs, len(allowedIDs) == 0, nil
}

func buildServerGroupListParams(
	filters serverGroupListFilters,
	allowAll bool,
	allowedIDs []pgtype.UUID,
) db.ListServerGroupsWithFiltersParams {
	return db.ListServerGroupsWithFiltersParams{
		ServerGroupIds: filters.ServerGroupIDs,
		Names:          filters.Names,
		Types:          filters.Types,
		Tags:           filters.Tags,
		ActiveSet:      filters.ActiveSet,
		Active:         filters.Active,
		SourceTypes:    filters.SourceTypes,
		BlueprintIds:   filters.BlueprintIDs,
		AllowAll:       allowAll,
		AllowedIds:     allowedIDs,
		LimitEnabled:   filters.Pagination.Enabled,
		PageLimit:      filters.Pagination.Limit,
		PageOffset:     filters.Pagination.Offset,
	}
}

func serverGroupIDs(serverGroups []db.ServerGroup) []pgtype.UUID {
	groupIDs := make([]pgtype.UUID, len(serverGroups))
	for i, serverGroup := range serverGroups {
		groupIDs[i] = serverGroup.ID
	}
	return groupIDs
}

func (s *HTTPNetworkScopedRequest) loadServerGroupStats(
	ctx context.Context,
	groupIDs []pgtype.UUID,
) (map[string]models.ServerGroupStats, error) {
	statsMap := make(map[string]models.ServerGroupStats)
	if len(groupIDs) == 0 {
		return statsMap, nil
	}

	statsRows, err := s.queries.GetServerGroupStats(ctx, groupIDs)
	if err == nil {
		mergeServerGroupStateStats(statsMap, statsRows)
	}

	runningServers, err := s.queries.GetRunningServersByGroups(ctx, groupIDs)
	if err == nil {
		if err := s.mergeServerGroupPlayerStats(ctx, statsMap, runningServers); err != nil {
			return nil, err
		}
	}
	return statsMap, nil
}

func mergeServerGroupStateStats(
	statsMap map[string]models.ServerGroupStats,
	rows []db.GetServerGroupStatsByNetworkRow,
) {
	for _, row := range rows {
		groupID := row.ServerGroupID.String()
		stats := statsMap[groupID]
		if stats.ServersByState == nil {
			stats.ServersByState = make(map[string]int)
		}
		stats.ServersByState[row.State] = int(row.Count)
		stats.TotalServers += int(row.Count)
		statsMap[groupID] = stats
	}
}

func (s *HTTPNetworkScopedRequest) mergeServerGroupPlayerStats(
	ctx context.Context,
	statsMap map[string]models.ServerGroupStats,
	servers []db.GetRunningServersByGroupsByNetworkRow,
) error {
	now := currentTime(s.clock)
	for _, server := range servers {
		groupID := server.ServerGroupID.String()
		stats := statsMap[groupID]
		if stats.ServersByState == nil {
			stats.ServersByState = make(map[string]int)
		}
		metrics, fresh, err := cache.LoadFreshServerMetrics(ctx, s.metricsStore, server.ID.String(), now)
		if err != nil {
			return err
		}
		if fresh {
			stats.OnlinePlayers += int(metrics.PlayerCount)
		}
		statsMap[groupID] = stats
	}
	return nil
}

func (s *HTTPNetworkScopedRequest) convertServerGroupsToSummaries(
	serverGroups []db.ServerGroup,
	statsMap map[string]models.ServerGroupStats,
) ([]models.ServerGroupSummary, error) {
	var summaries []models.ServerGroupSummary
	for _, serverGroup := range serverGroups {
		summary, err := s.convertServerGroupToSummary(serverGroup)
		if err != nil {
			return nil, err
		}
		stats, exists := statsMap[serverGroup.ID.String()]
		if !exists {
			stats.ServersByState = make(map[string]int)
		}
		summary.Stats = stats
		summaries = append(summaries, summary)
	}
	return summaries, nil
}

// handleDeleteServerGroup godoc
// @Summary Delete a server group
// @Description Delete an existing server group
// @Tags server-groups
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string true "Server Group ID"
// @Success 200 {object} models.DeleteServerGroupResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_server_group
// @Router /v0/server-groups [delete]
func (s *HTTPNetworkScopedRequest) handleDeleteServerGroup(writer http.ResponseWriter, request *http.Request) {

	// Validate network credentials from headers

	serverGroupUUID, ok := getRequiredUUIDParam(writer, request, "server_group_id")
	if !ok {
		return
	}
	serverGroupID := serverGroupUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = serverGroupID
	}

	// Check if server group exists and get its details first
	serverGroup, ok := s.loadServerGroupForNetwork(request.Context(), writer, serverGroupUUID)
	if !ok {
		return
	}

	if err := s.executeServerGroupDelete(request.Context(), serverGroupUUID); err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to delete server group")
		return
	}

	response := models.DeleteServerGroupResponse{
		ServerGroupID: serverGroup.ID.String(),
		Name:          serverGroup.Name,
		Message:       "Server group deleted successfully",
	}

	config, err := s.convertServerGroupToProtoConfig(*serverGroup)
	if err == nil {
		s.publisher.ServerGroupDeleted(s.networkID, serverGroup.ID.String(), serverGroup.Name, config)
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// executeServerGroupDelete deletes an unused server group.
func (s *HTTPNetworkScopedRequest) executeServerGroupDelete(ctx context.Context, serverGroupID pgtype.UUID) error {
	return s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		// Lock the row so the audit event records what is deleted.
		existing, err := txQueries.GetServerGroupForUpdate(ctx, serverGroupID)
		if err != nil {
			return scopedLookupOperationError(err, "Server group not found", "Failed to retrieve server group")
		}
		usage, err := txQueries.GetServerGroupTotalUsage(ctx, serverGroupID)
		if err != nil {
			return internalOperationError(err, "Failed to check server group usage")
		}
		if usage > 0 {
			return conflictOperationError("Cannot delete server group: it has active servers")
		}
		if err := txQueries.DeleteServerGroup(ctx, serverGroupID); err != nil {
			return err
		}

		return s.recordServerGroupWriteAuditEvent(ctx, txQueries, audit.ActionServerGroupsDelete, &existing, nil)
	})
}
