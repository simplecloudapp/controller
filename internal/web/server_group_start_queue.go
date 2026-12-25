package web

import (
	"context"
	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/pgutil"
	"controller-v2/internal/server"
	"controller-v2/internal/wideevent"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

// handleQueueServerGroupStart godoc
// @Summary Queue a server group start
// @Description Persist one queued server start for a server group. The reconciler starts a server for it when the group has capacity and a server host has room, waiting up to 5 minutes for an active server host with room, and otherwise marks the start failed with a reason
// @Tags server-groups
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.QueueServerGroupStartRequest true "Server group start queue request"
// @Success 202 {object} models.QueueServerGroupStartResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID queue_server_group_start
// @Router /v0/server-groups/start-queue [post]
func (s *HTTPNetworkScopedRequest) handleQueueServerGroupStart(writer http.ResponseWriter, request *http.Request) {
	var req models.QueueServerGroupStartRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	group, err := s.resolveQueuedStartGroup(request.Context(), req)
	if err != nil {
		if isQueuedStartLookupError(err) {
			respondWithInternalError(writer, err, "Failed to resolve server group")
			return
		}
		status, message := mapStartServerError(err)
		respondWithError(writer, status, message)
		return
	}

	if err := s.requirePermission(writer, auth.ResourceServerGroups, auth.ActionExecute, group.ID.String()); err != nil {
		return
	}
	if !group.Active {
		respondWithError(writer, http.StatusBadRequest, "Server group is inactive")
		return
	}
	if isSlotsScalingGroup(group) {
		respondWithError(writer, http.StatusBadRequest, "Server start queue is only supported for groups with servers autoscaler")
		return
	}

	manualStart, err := s.queueServerGroupStart(request.Context(), *group)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to queue server start")
		return
	}

	queuedStarts, err := s.queries.GetManualServerStarts(request.Context())
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve queued starts")
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = group.ID.String()
		event.Add(zap.String("manual_server_start_id", manualStart.ID.String()))
	}

	respondWithJSON(writer, http.StatusAccepted, models.QueueServerGroupStartResponse{
		ServerGroupID:   group.ID.String(),
		ServerGroupName: group.Name,
		QueuedStarts:    countQueuedStartsForGroup(queuedStarts, group.ID),
		Message:         "Server start queued successfully",
	})
}

// handleListServerGroupStartQueue godoc
// @Summary List queued server group starts
// @Description List queued server starts aggregated by server group
// @Tags server-groups
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.ListServerGroupStartQueueResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_server_group_start_queue
// @Router /v0/server-groups/start-queue [get]
func (s *HTTPNetworkScopedRequest) handleListServerGroupStartQueue(writer http.ResponseWriter, request *http.Request) {
	filter, err := s.requireListPermission(writer, auth.ResourceServerGroups, auth.ActionRead)
	if err != nil {
		return
	}

	var allowedIDs []pgtype.UUID
	if !filter.AllowAll {
		parsedIDs, parseErr := parseServerGroupPermissionIDs(filter.AllowedIDs)
		if parseErr != nil {
			respondWithInternalError(writer, parseErr, "Invalid server group permission scope")
			return
		}
		allowedIDs = parsedIDs
		if len(allowedIDs) == 0 {
			respondWithJSON(writer, http.StatusOK, models.ListServerGroupStartQueueResponse{
				Items: []models.ServerGroupStartQueueEntry{},
			})
			return
		}
	}

	serverGroups, err := s.queries.ListServerGroupsFiltered(request.Context(), nil, allowedIDs)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve server groups")
		return
	}
	queuedStarts, err := s.queries.GetManualServerStarts(request.Context())
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve queued starts")
		return
	}

	respondWithJSON(writer, http.StatusOK, buildServerGroupStartQueueResponse(serverGroups, queuedStarts))
}

// handleClearServerGroupStartQueue godoc
// @Summary Clear queued server group starts
// @Description Clear all queued server starts for one server group
// @Tags server-groups
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_group_id query string true "Server Group ID"
// @Success 200 {object} models.ClearServerGroupStartQueueResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID clear_server_group_start_queue
// @Router /v0/server-groups/start-queue [delete]
func (s *HTTPNetworkScopedRequest) handleClearServerGroupStartQueue(writer http.ResponseWriter, request *http.Request) {
	serverGroupUUID, ok := getRequiredUUIDParam(writer, request, "server_group_id")
	if !ok {
		return
	}

	serverGroup, ok := s.loadServerGroupForNetwork(request.Context(), writer, serverGroupUUID)
	if !ok {
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerGroupID = serverGroup.ID.String()
	}

	if err := s.clearServerGroupStartQueue(request.Context(), *serverGroup); err != nil {
		respondWithInternalError(writer, err, "Failed to clear server start queue")
		return
	}

	respondWithJSON(writer, http.StatusOK, models.ClearServerGroupStartQueueResponse{
		ServerGroupID:   serverGroup.ID.String(),
		ServerGroupName: serverGroup.Name,
		Message:         "Server start queue cleared successfully",
	})
}

// queueServerGroupStart queues one server start for the reconciler.
func (s *HTTPNetworkScopedRequest) queueServerGroupStart(ctx context.Context, group db.ServerGroup) (db.ManualServerStart, error) {
	var manualStart db.ManualServerStart
	err := s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		var err error
		manualStart, err = queries.CreateManualServerStart(ctx, db.CreateManualServerStartParams{
			ServerGroupID: group.ID,
		})
		if err != nil {
			return err
		}
		return s.recordAuditEvent(ctx, queries, serverGroupActionAuditDraft(audit.ActionServerGroupsQueueStart, group))
	})
	return manualStart, err
}

// clearServerGroupStartQueue deletes every queued start of a server group.
func (s *HTTPNetworkScopedRequest) clearServerGroupStartQueue(ctx context.Context, group db.ServerGroup) error {
	return s.withNetworkTransaction(ctx, func(queries dbscope.NetworkQueries) error {
		if err := queries.DeleteManualServerStartsForGroup(ctx, group.ID); err != nil {
			return err
		}
		return s.recordAuditEvent(ctx, queries, serverGroupActionAuditDraft(audit.ActionServerGroupsClearStartQueue, group))
	})
}

func isQueuedStartLookupError(err error) bool {
	return err != nil &&
		!errors.Is(err, server.ErrMissingServerGroup) &&
		!errors.Is(err, server.ErrInvalidServerGroupID) &&
		!errors.Is(err, server.ErrServerGroupNotFound)
}

func (s *HTTPNetworkScopedRequest) resolveQueuedStartGroup(ctx context.Context, req models.QueueServerGroupStartRequest) (*db.ServerGroup, error) {
	groupID := ""
	if req.ServerGroupID != nil {
		groupID = strings.TrimSpace(*req.ServerGroupID)
	}
	groupName := ""
	if req.ServerGroupName != nil {
		groupName = strings.TrimSpace(*req.ServerGroupName)
	}

	if groupID == "" && groupName == "" {
		return nil, server.ErrMissingServerGroup
	}

	if groupID != "" && groupName == "" {
		return s.resolveServerGroupByID(ctx, groupID)
	}
	if groupID == "" && groupName != "" {
		return s.resolveServerGroupByName(ctx, groupName)
	}

	// Both provided — resolve each and verify they match.
	byID, err := s.resolveServerGroupByID(ctx, groupID)
	if err != nil {
		return nil, err
	}
	byName, err := s.resolveServerGroupByName(ctx, groupName)
	if err != nil {
		return nil, err
	}
	if byID.ID != byName.ID {
		return nil, server.ErrServerGroupNotFound
	}
	return byID, nil
}

func (s *HTTPNetworkScopedRequest) resolveServerGroupByID(ctx context.Context, groupID string) (*db.ServerGroup, error) {
	var serverGroupUUID pgtype.UUID
	if err := serverGroupUUID.Scan(groupID); err != nil {
		return nil, server.ErrInvalidServerGroupID
	}
	group, err := s.queries.GetServerGroup(ctx, serverGroupUUID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, server.ErrServerGroupNotFound
		}
		return nil, fmt.Errorf("get server group by id: %w", err)
	}
	return &group, nil
}

func (s *HTTPNetworkScopedRequest) resolveServerGroupByName(ctx context.Context, groupName string) (*db.ServerGroup, error) {
	group, err := s.queries.GetServerGroupByName(ctx, groupName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, server.ErrServerGroupNotFound
		}
		return nil, fmt.Errorf("get server group by name: %w", err)
	}
	return &group, nil
}

func isSlotsScalingGroup(group *db.ServerGroup) bool {
	if group == nil || len(group.ScalingConfig) == 0 {
		return false
	}

	var scalingConfig models.ScalingConfig
	if err := json.Unmarshal(group.ScalingConfig, &scalingConfig); err != nil {
		return false
	}

	return scalingConfig.ScalingMode == models.ScalingModeSlots
}

func buildServerGroupStartQueueResponse(serverGroups []db.ServerGroup, queuedStarts []db.ManualServerStart) models.ListServerGroupStartQueueResponse {
	startsByGroup := make(map[[16]byte][]db.ManualServerStart, len(serverGroups))
	for _, queuedStart := range queuedStarts {
		startsByGroup[queuedStart.ServerGroupID.Bytes] = append(startsByGroup[queuedStart.ServerGroupID.Bytes], queuedStart)
	}

	response := models.ListServerGroupStartQueueResponse{
		Items: make([]models.ServerGroupStartQueueEntry, 0),
	}
	for _, group := range serverGroups {
		entry, ok := buildServerGroupStartQueueEntry(group, startsByGroup[group.ID.Bytes])
		if !ok {
			continue
		}

		response.Items = append(response.Items, entry)
		response.QueuedStarts += entry.QueuedStarts
		response.FailedStarts += entry.FailedStarts
		response.TotalStarts += entry.TotalStarts
	}

	sort.Slice(response.Items, func(i, j int) bool {
		if response.Items[i].QueuedStarts == response.Items[j].QueuedStarts {
			if response.Items[i].FailedStarts == response.Items[j].FailedStarts {
				if response.Items[i].TotalStarts == response.Items[j].TotalStarts {
					return response.Items[i].ServerGroupName < response.Items[j].ServerGroupName
				}
				return response.Items[i].TotalStarts > response.Items[j].TotalStarts
			}
			return response.Items[i].FailedStarts > response.Items[j].FailedStarts
		}
		return response.Items[i].QueuedStarts > response.Items[j].QueuedStarts
	})

	response.Count = len(response.Items)
	return response
}

func buildServerGroupStartQueueEntry(group db.ServerGroup, starts []db.ManualServerStart) (models.ServerGroupStartQueueEntry, bool) {
	if len(starts) == 0 {
		return models.ServerGroupStartQueueEntry{}, false
	}

	entry := models.ServerGroupStartQueueEntry{
		ServerGroupID:   group.ID.String(),
		ServerGroupName: group.Name,
		Starts:          make([]models.ManualServerStartQueueItem, 0, len(starts)),
	}
	for _, start := range starts {
		entry.Starts = append(entry.Starts, models.ManualServerStartQueueItem{
			ID:            start.ID.String(),
			CreatedAt:     formatQueueStartTime(start.CreatedAt),
			Status:        start.Status,
			FailureReason: pgutil.TextPtr(start.FailureReason),
		})
		if start.Status == models.ManualServerStartStatusFailed {
			entry.FailedStarts++
			continue
		}
		entry.QueuedStarts++
	}

	entry.TotalStarts = len(entry.Starts)
	return entry, true
}

func formatQueueStartTime(value pgtype.Timestamptz) string {
	return formatTimestamptz(value)
}

func countQueuedStartsForGroup(queuedStarts []db.ManualServerStart, groupID pgtype.UUID) int {
	count := 0
	for _, queuedStart := range queuedStarts {
		if queuedStart.ServerGroupID == groupID && queuedStart.Status != models.ManualServerStartStatusFailed {
			count++
		}
	}
	return count
}
