package web

import (
	"context"
	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	"controller-v2/internal/wideevent"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// handleStopAllServers godoc
// @Summary Stop all servers in a server group
// @Description Send stop commands to all running servers in a server group
// @Tags server-groups
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string true "Server Group ID"
// @Success 200 {object} models.StopAllServersResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID stop_all_servers
// @Router /v0/server-groups/stop-all [post]
func (s *HTTPNetworkScopedRequest) handleStopAllServers(writer http.ResponseWriter, request *http.Request) {
	serverGroupUUID, ok := getRequiredUUIDParam(writer, request, "server_group_id")
	if !ok {
		return
	}
	serverGroupID := serverGroupUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = serverGroupID
	}

	group, ok := s.loadServerGroupForNetwork(request.Context(), writer, serverGroupUUID)
	if !ok {
		return
	}

	servers, err := s.queries.GetServersForServerGroup(request.Context(), serverGroupUUID)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve servers")
		return
	}

	serverIDsToStop := make([]string, 0, len(servers))
	for _, srv := range servers {
		if srv.State == util.ServerStateStopped || srv.State == util.ServerStateStopping || srv.State == util.ServerStateCleanup {
			continue
		}
		serverIDsToStop = append(serverIDsToStop, srv.ID.String())
	}

	// Record before stopping anything: the event means the request was
	// accepted, and no server may stop without one.
	if err := s.recordAuditEvent(request.Context(), s.queries, serverGroupActionAuditDraft(audit.ActionServerGroupsStopAll, *group)); err != nil {
		respondWithInternalError(writer, err, "Failed to stop servers")
		return
	}

	result, err := s.stopService.StopServers(request.Context(), s.scope, serverIDsToStop)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to stop servers")
		return
	}

	response := models.StopAllServersResponse{
		ServerGroupID:  serverGroupID,
		ServersStopped: len(result.StoppedServerIDs),
		Message:        "Stop command sent to all servers",
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// @Summary Start a rolling restart
// @Description Start a durable rolling restart for a server group using SLOTS scaling mode. Other scaling modes return 400. Restarts servers one by one while ensuring availability.
// @Tags server-groups
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.RollingRestartRequest true "Rolling restart configuration"
// @Success 202 {object} models.RollingRestartResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID start_rolling_restart
// @Router /v0/server-groups/rolling-restart [post]
func (s *HTTPNetworkScopedRequest) handleStartRollingRestart(writer http.ResponseWriter, request *http.Request) {
	var req models.RollingRestartRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if req.ServerGroupID == "" {
		respondWithError(writer, http.StatusBadRequest, "server_group_id is required")
		return
	}

	// Permission check for the specific group
	if err := s.requirePermission(writer, auth.ResourceServerGroups, auth.ActionExecute, req.ServerGroupID); err != nil {
		return
	}

	var serverGroupUUID pgtype.UUID
	if err := serverGroupUUID.Scan(req.ServerGroupID); err != nil {
		respondWithError(writer, http.StatusBadRequest, "Invalid server group ID format")
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = req.ServerGroupID
	}

	group, ok := s.loadServerGroupForNetwork(request.Context(), writer, serverGroupUUID)
	if !ok {
		return
	}
	var scaling models.ScalingConfig
	if err := json.Unmarshal(group.ScalingConfig, &scaling); err != nil {
		respondWithInternalError(writer, err, "Failed to read server group scaling configuration")
		return
	}
	if scaling.ScalingMode != models.ScalingModeSlots {
		respondWithError(writer, http.StatusBadRequest, "Rolling restarts require SLOTS scaling mode")
		return
	}

	if err := s.startServerGroupRollingRestart(request.Context(), *group); err != nil {
		respondWithInternalError(writer, err, "Failed to save rolling restart state")
		return
	}

	response := models.RollingRestartResponse{
		GroupID: req.ServerGroupID,
		Status:  "active",
		Message: "Rolling restart initiated",
	}

	respondWithJSON(writer, http.StatusAccepted, response)
}

// @Summary Get rolling restart status
// @Description Get the status of a rolling restart for a server group
// @Tags server-groups
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param group_id query string true "Server Group ID"
// @Success 200 {object} models.RollingRestartStatusResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID get_rolling_restart_status
// @Router /v0/server-groups/rolling-restart [get]
func (s *HTTPNetworkScopedRequest) handleGetRollingRestartStatus(writer http.ResponseWriter, request *http.Request) {
	groupUUID, ok := getRequiredUUIDParam(writer, request, "group_id")
	if !ok {
		return
	}
	groupID := groupUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = groupID
	}

	if _, ok := s.loadServerGroupForNetwork(request.Context(), writer, groupUUID); !ok {
		return
	}

	state, err := s.queries.GetRollingRestart(request.Context(), groupUUID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		respondWithInternalError(writer, err, "Failed to retrieve rolling restart state")
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		response := models.RollingRestartStatusResponse{
			GroupID: groupID,
			Active:  false,
		}
		respondWithJSON(writer, http.StatusOK, response)
		return
	}

	response := models.RollingRestartStatusResponse{
		GroupID:   groupID,
		Active:    true,
		Timestamp: formatTimestamp(state.StartedAt.Time),
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// @Summary Cancel a rolling restart
// @Description Cancel an in-progress rolling restart for a server group
// @Tags server-groups
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param group_id query string true "Server Group ID"
// @Success 200 {object} models.CancelRollingRestartResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID cancel_rolling_restart
// @Router /v0/server-groups/rolling-restart [delete]
func (s *HTTPNetworkScopedRequest) handleCancelRollingRestart(writer http.ResponseWriter, request *http.Request) {
	groupUUID, ok := getRequiredUUIDParam(writer, request, "group_id")
	if !ok {
		return
	}
	groupID := groupUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = groupID
	}

	group, ok := s.loadServerGroupForNetwork(request.Context(), writer, groupUUID)
	if !ok {
		return
	}

	if err := s.cancelServerGroupRollingRestart(request.Context(), *group); err != nil {
		respondWithInternalError(writer, err, "Failed to cancel rolling restart")
		return
	}

	response := models.CancelRollingRestartResponse{
		GroupID: groupID,
		Status:  "cancelled",
		Message: "Rolling restart cancelled",
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// startServerGroupRollingRestart starts or replaces a group's rolling restart.
func (s *HTTPNetworkScopedRequest) startServerGroupRollingRestart(ctx context.Context, group db.ServerGroup) error {
	return s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		if err := queries.StartRollingRestart(ctx, group.ID); err != nil {
			return err
		}
		return s.recordAuditEvent(ctx, queries, serverGroupActionAuditDraft(audit.ActionServerGroupsStartRollingRestart, group))
	})
}

// cancelServerGroupRollingRestart cancels a group's rolling restart.
func (s *HTTPNetworkScopedRequest) cancelServerGroupRollingRestart(ctx context.Context, group db.ServerGroup) error {
	return s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		if err := queries.DeleteRollingRestart(ctx, group.ID); err != nil {
			return err
		}
		return s.recordAuditEvent(ctx, queries, serverGroupActionAuditDraft(audit.ActionServerGroupsCancelRollingRestart, group))
	})
}
