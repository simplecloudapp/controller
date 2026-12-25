package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/events"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	"controller-v2/internal/server"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

const (
	serverListDBCacheNamespace = "servers:list:db:v2"
	serverListDBCacheTTL       = 2 * time.Second
)

type serverPatchTransactionStage string

const (
	serverPatchTransactionStagePatch    serverPatchTransactionStage = "patch"
	serverPatchTransactionStageRetrieve serverPatchTransactionStage = "retrieve"
	serverPatchTransactionStageDecode   serverPatchTransactionStage = "decode"
	serverPatchTransactionStageConfig   serverPatchTransactionStage = "config"
)

type serverPatchTransactionError struct {
	stage serverPatchTransactionStage
	cause error
}

func (e serverPatchTransactionError) Error() string {
	return e.cause.Error()
}

func (e serverPatchTransactionError) Unwrap() error {
	return e.cause
}

type serverPatchTransactionResult struct {
	previousServer db.Server
	serverRecord   db.Server
	response       models.PatchServerResponse
	configs        *server.Configs
}

// handleServerCommand godoc
// @Summary Send command to server
// @Description Send a command to a running server via NATS
// @Tags servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_id query string true "Server ID"
// @Param request body models.SendCommandRequest true "Command to send"
// @Success 200 {object} models.SendCommandResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID send_command
// @Router /v0/servers/command [post]
func (s *HTTPNetworkScopedRequest) handleServerCommand(writer http.ResponseWriter, request *http.Request) {

	serverUUID, ok := getRequiredUUIDParam(writer, request, "server_id")
	if !ok {
		return
	}
	serverID := serverUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerID = serverID
	}

	var req models.SendCommandRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if req.Command == "" {
		respondWithError(writer, http.StatusBadRequest, "Command is required")
		return
	}

	serverRecord, err := s.queries.GetServer(request.Context(), serverUUID)
	if err != nil {
		respondWithError(writer, http.StatusNotFound, "Server not found")
		return
	}

	if err := s.requireServerPermissionForRecord(writer, auth.ActionExecute, &serverRecord); err != nil {
		return
	}

	// Record before publishing: the event means the request was accepted, and
	// no command may reach the server without one.
	if err := s.recordServerCommandAuditEvent(request.Context(), s.queries, serverRecord); err != nil {
		respondWithInternalError(writer, err, "Failed to send command")
		return
	}

	channelName := fmt.Sprintf("%s.server.%s.command", s.networkID, serverID)
	if err := s.natsManager.Publish(channelName, []byte(req.Command)); err != nil {
		respondWithInternalError(writer, err, "Failed to send command")
		return
	}

	response := models.SendCommandResponse{
		ServerID: serverID,
		Command:  req.Command,
		Message:  "Command sent successfully",
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleExecuteServerWorkflow godoc
// @Summary Execute a manual workflow for a server
// @Description Execute a configured manual workflow for a running server
// @Tags servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_id query string true "Server ID"
// @Param request body models.ExecuteManualWorkflowRequest true "Manual workflow execution request"
// @Success 200 {object} models.ExecuteServerWorkflowResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID execute_server_workflow
// @Router /v0/servers/workflows/manual [post]
func (s *HTTPNetworkScopedRequest) handleExecuteServerWorkflow(writer http.ResponseWriter, request *http.Request) {
	serverUUID, ok := getRequiredUUIDParam(writer, request, "server_id")
	if !ok {
		return
	}
	serverID := serverUUID.String()

	var req models.ExecuteManualWorkflowRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	req.WorkflowID = strings.TrimSpace(req.WorkflowID)
	if req.WorkflowID == "" {
		respondWithError(writer, http.StatusBadRequest, "workflow_id is required")
		return
	}

	serverRecord, ok := s.loadServerForNetwork(request.Context(), writer, serverUUID)
	if !ok {
		return
	}

	if err := s.requireServerPermissionForRecord(writer, auth.ActionExecute, serverRecord); err != nil {
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerID = serverID
	}

	// Record once the request is valid, before the workflow request is
	// dispatched: the event means the request was accepted.
	recordAccepted := func(accepted db.Server) error {
		return s.recordServerWorkflowAuditEvent(request.Context(), s.queries, accepted, req.WorkflowID)
	}
	result, err := s.manualWorkflowService.ExecuteForServer(request.Context(), s.scope, serverID, req.WorkflowID, recordAccepted)
	if errors.Is(err, errAuditRecordFailed) {
		respondWithInternalError(writer, err, "Failed to execute manual workflow")
		return
	}
	if err != nil {
		status, message := mapManualWorkflowError(err)
		respondWithError(writer, status, message)
		return
	}

	success := len(result.SucceededServerIDs) > 0
	var errorMessage *string
	if !success && len(result.FailedServers) > 0 {
		message := result.FailedServers[0].ErrorMessage
		errorMessage = &message
	}

	response := models.ExecuteServerWorkflowResponse{
		ServerID:     serverID,
		WorkflowID:   req.WorkflowID,
		Success:      success,
		ErrorMessage: errorMessage,
		Message:      "Manual workflow execution completed",
	}
	respondWithJSON(writer, http.StatusOK, response)
}

func mapStopServerError(err error) (int, string) {
	switch {
	case errors.Is(err, server.ErrInvalidServerID):
		return http.StatusBadRequest, "Invalid server ID format"
	case errors.Is(err, server.ErrServerNotFound):
		return http.StatusNotFound, "Server not found"
	case errors.Is(err, server.ErrServerAlreadyStopped):
		return http.StatusBadRequest, "Server is already stopped or stopping"
	default:
		return http.StatusInternalServerError, "Failed to stop server"
	}
}

func mapStartServerError(err error) (int, string) {
	switch {
	case errors.Is(err, server.ErrMissingServerGroup):
		return http.StatusBadRequest, "Either server_group_id or server_group_name is required"
	case errors.Is(err, server.ErrInvalidServerGroupID):
		return http.StatusBadRequest, "Invalid server group ID format"
	case errors.Is(err, server.ErrServerGroupNotFound):
		return http.StatusNotFound, "Server group not found"
	case errors.Is(err, server.ErrNoCapacity):
		return http.StatusBadRequest, "No capacity available to start server"
	default:
		return http.StatusInternalServerError, "Failed to start server"
	}
}

func mapManualWorkflowError(err error) (int, string) {
	switch {
	case errors.Is(err, server.ErrInvalidServerID):
		return http.StatusBadRequest, "Invalid server ID format"
	case errors.Is(err, server.ErrServerNotFound):
		return http.StatusNotFound, "Server not found"
	case errors.Is(err, server.ErrInvalidServerGroupID):
		return http.StatusBadRequest, "Invalid server group ID format"
	case errors.Is(err, server.ErrServerGroupNotFound):
		return http.StatusNotFound, "Server group not found"
	case errors.Is(err, server.ErrInvalidPersistentServerID):
		return http.StatusBadRequest, "Invalid persistent server ID format"
	case errors.Is(err, server.ErrPersistentServerNotFound):
		return http.StatusNotFound, "Persistent server not found"
	case errors.Is(err, server.ErrInvalidWorkflowID):
		return http.StatusBadRequest, "Invalid workflow ID"
	case errors.Is(err, server.ErrWorkflowNotConfigured):
		return http.StatusBadRequest, "Workflow is not configured for manual execution"
	case errors.Is(err, server.ErrServerNotRunning):
		return http.StatusBadRequest, "Server must be in STARTING, AVAILABLE, or INGAME state"
	case errors.Is(err, server.ErrServerNotAssigned):
		return http.StatusBadRequest, "Server is not assigned to a serverhost"
	case errors.Is(err, server.ErrServerOwnership):
		return http.StatusBadRequest, "Server does not belong to a server group or persistent server"
	case errors.Is(err, server.ErrWorkflowDispatchFailed):
		return http.StatusInternalServerError, "Failed to dispatch workflow execution request"
	case errors.Is(err, server.ErrWorkflowExecutionFailed):
		return http.StatusInternalServerError, "Manual workflow execution failed"
	default:
		return http.StatusInternalServerError, "Failed to execute manual workflow"
	}
}

func mapManualWorkflowFailures(
	failures []server.ManualWorkflowExecutionFailure,
) []models.ExecuteManualWorkflowFailure {
	mapped := make([]models.ExecuteManualWorkflowFailure, 0, len(failures))
	for _, failure := range failures {
		mapped = append(mapped, models.ExecuteManualWorkflowFailure{
			ServerID:     failure.ServerID,
			ErrorMessage: failure.ErrorMessage,
		})
	}
	return mapped
}

// handleListServers godoc
// @Summary List servers
// @Description Get a list of servers for a network with optional filters. Returns comprehensive server information including server group or persistent server details, blueprint information, and workflow configurations. Filters for type, name, and tags work with both server groups and persistent servers.
// @Tags servers
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_id query string false "Filter by server ID(s), comma-separated"
// @Param server_group_id query string false "Filter by server group ID(s), comma-separated"
// @Param state query string false "Filter by state(s), comma-separated (e.g., AVAILABLE,STARTING)"
// @Param serverhost_id query string false "Filter by serverhost ID(s), comma-separated"
// @Param persistent_server_id query string false "Filter by persistent server ID(s), comma-separated"
// @Param type query string false "Filter by type(s), comma-separated (matches server group type OR persistent server type)"
// @Param name query string false "Filter by name(s), comma-separated (matches server group name OR persistent server name)"
// @Param tags query string false "Filter by tag(s), comma-separated (matches if any tag matches in server group OR persistent server)"
// @Param numerical_id query string false "Filter by numerical ID(s), comma-separated (e.g., 1,5,10)"
// @Param sort_by query string false "Sort field: created_at, updated_at, numerical_id, state"
// @Param sort_order query string false "Sort order: asc, desc" Enums(asc, desc) default(asc)
// @Param limit query int false "Maximum number of results (1-500)"
// @Param offset query int false "Number of results to skip; requires limit" default(0)
// @Success 200 {object} models.ListServersResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_servers
// @Router /v0/servers [get]
func (s *HTTPNetworkScopedRequest) handleListServers(writer http.ResponseWriter, request *http.Request) {

	permissionFilter, ok := s.resolveServerReadFilter(writer)
	if !ok {
		return
	}

	filters, err := parseServerListFilters(request)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, err.Error())
		return
	}

	servers, dbCacheHit, err := s.listServersWithOptionalDBCache(request, permissionFilter, db.ListServersWithFiltersParams{
		ServerIds:                  filters.ServerIDs,
		ServerGroupIds:             filters.ServerGroupIDs,
		States:                     filters.States,
		ServerhostIds:              filters.ServerhostIDs,
		PersistentServerIds:        filters.PersistentServerIDs,
		Types:                      filters.Types,
		Tags:                       filters.Tags,
		Names:                      filters.Names,
		NumericalIds:               filters.NumericalIDs,
		AllowAll:                   permissionFilter.allowAll,
		AllowedServerIds:           permissionFilter.directServerIDs,
		GroupWildcard:              permissionFilter.groupWildcard,
		AllowedGroupIds:            permissionFilter.allowedGroupIDs,
		PersistentWildcard:         permissionFilter.persistentWildcard,
		AllowedPersistentServerIds: permissionFilter.allowedPSIDs,
		SortBy:                     filters.SortBy,
		SortOrder:                  filters.SortOrder,
		LimitEnabled:               filters.Pagination.Enabled,
		PageLimit:                  filters.Pagination.Limit,
		PageOffset:                 filters.Pagination.Offset,
	})

	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve servers")
		return
	}
	if event := wideevent.FromContext(request.Context()); event != nil {
		event.Add(zap.Bool("db_cache_hit", dbCacheHit))
	}
	if dbCacheHit {
		writer.Header().Set("X-DB-Cache", "HIT")
	} else if s.canCacheServerListDBRows(permissionFilter) {
		writer.Header().Set("X-DB-Cache", "MISS")
	}

	var serverList []models.ServerSummary
	for _, server := range servers {
		summary, convertErr := s.convertServerRowToSummary(request.Context(), server)
		if convertErr != nil {
			if event := wideevent.FromContext(request.Context()); event != nil {
				event.SetError("server_response_decode_failed", convertErr.Error())
			}
			respondWithError(writer, http.StatusInternalServerError, "Failed to decode server data")
			return
		}
		serverList = append(serverList, summary)
	}

	// Add result count to wide event
	if event := wideevent.FromContext(request.Context()); event != nil {
		count := len(serverList)
		event.ResultCount = &count
	}

	response := models.ListServersResponse{
		Servers: serverList,
		Count:   len(serverList),
	}

	respondWithJSON(writer, http.StatusOK, response)
}

func (s *HTTPNetworkScopedRequest) listServersWithOptionalDBCache(
	request *http.Request,
	permissionFilter serverPermissionFilter,
	params db.ListServersWithFiltersParams,
) ([]db.ListServersWithFiltersRow, bool, error) {
	if !s.canCacheServerListDBRows(permissionFilter) {
		servers, err := s.queries.ListServersWithFilters(request.Context(), params)
		return servers, false, err
	}

	cacheKey := buildServerListDBCacheKey(s.networkID, sortedQueryString(request.URL.Query()))
	var cached []db.ListServersWithFiltersRow
	if err := s.responseCache.Get(request.Context(), cacheKey, &cached); err == nil {
		return cached, true, nil
	}

	servers, err := s.queries.ListServersWithFilters(request.Context(), params)
	if err != nil {
		return nil, false, err
	}

	_ = s.responseCache.Set(request.Context(), cacheKey, servers, serverListDBCacheTTL)
	return servers, false, nil
}

func (s *HTTPNetworkScopedRequest) canCacheServerListDBRows(permissionFilter serverPermissionFilter) bool {
	return s.responseCache != nil && permissionFilter.allowAll
}

func buildServerListDBCacheKey(networkID string, queryString string) string {
	hash := sha256.Sum256([]byte(queryString))
	return fmt.Sprintf("%s:%s:%s", serverListDBCacheNamespace, networkID, hex.EncodeToString(hash[:8]))
}

// handleStopServer godoc
// @Summary Stop a server
// @Description Stop an existing server
// @Tags servers
// @Param X-Network-ID header string true "Network ID"
// @Param server_id query string true "Server ID"
// @Success 200 {object} models.StopServerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID stop_server
// @Router /v0/servers [delete]
func (s *HTTPNetworkScopedRequest) handleStopServer(writer http.ResponseWriter, request *http.Request) {

	serverUUID, ok := getRequiredUUIDParam(writer, request, "server_id")
	if !ok {
		return
	}
	serverID := serverUUID.String()

	// Get server to check permission with inheritance
	serverRecord, ok := s.loadServerForNetwork(request.Context(), writer, serverUUID)
	if !ok {
		return
	}
	if err := s.requireServerPermissionForRecord(writer, auth.ActionExecute, serverRecord); err != nil {
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerID = serverID
	}

	// The audit event is recorded in the transaction that moves the server to
	// STOPPING, so it exists exactly when the server starts stopping. If
	// recording fails, the server does not stop and nothing goes to NATS.
	acceptance := s.serverStopAuditAcceptance(request.Context())
	if err := s.stopService.StopServer(request.Context(), s.scope, serverID, acceptance); err != nil {
		if errors.Is(err, errAuditRecordFailed) {
			respondWithInternalError(writer, err, "Failed to stop server")
			return
		}
		status, message := mapStopServerError(err)
		respondWithError(writer, status, message)
		return
	}

	response := models.StopServerResponse{
		ServerID: serverID,
		State:    util.ServerStateStopping,
		Message:  "Server stop request sent successfully",
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleDeleteServer godoc
// @Summary Delete a server row from the database
// @Description Delete a server row from the database without stopping the server or publishing events
// @Tags servers
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_id query string true "Server ID"
// @Success 200 {object} models.DeleteServerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 403 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_server
// @Router /v0/servers/database [delete]
func (s *HTTPNetworkScopedRequest) handleDeleteServer(writer http.ResponseWriter, request *http.Request) {
	serverUUID, ok := getRequiredUUIDParam(writer, request, "server_id")
	if !ok {
		return
	}

	serverRecord, ok := s.loadServerForNetwork(request.Context(), writer, serverUUID)
	if !ok {
		return
	}

	if err := s.requireServerPermissionForRecord(writer, auth.ActionDelete, serverRecord); err != nil {
		return
	}

	if err := s.executeServerDelete(request.Context(), serverUUID); err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to delete server")
		return
	}

	response := models.DeleteServerResponse{
		ServerID: serverRecord.ID.String(),
		Message:  "Server row deleted successfully",
	}
	respondWithJSON(writer, http.StatusOK, response)
}

// executeServerDelete deletes a server row in a network transaction.
func (s *HTTPNetworkScopedRequest) executeServerDelete(ctx context.Context, serverID pgtype.UUID) error {
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		// Lock the row so the audit event records what is deleted.
		existing, err := txQueries.GetServerForUpdate(ctx, serverID)
		if err != nil {
			return scopedLookupOperationError(err, "Server not found", "Failed to retrieve server")
		}
		// No cache I/O while the transaction holds the row lock: a slow cache
		// would hold up concurrent writers to this server.
		if err := txQueries.DeleteServerWithoutCacheInvalidation(ctx, serverID); err != nil {
			return err
		}
		return s.recordServerWriteAuditEvent(ctx, txQueries, audit.ActionServersDelete, &existing, nil)
	})
	if err != nil {
		return err
	}
	s.queries.InvalidateServerStatusSnapshot(ctx, serverID)
	return nil
}

// handlePatchServer godoc
// @Summary Partially update a server
// @Description Partially update an existing server's configuration. Runtime observation fields such as player_count are read-only.
// @Tags servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server_id query string true "Server ID"
// @Param request body models.PatchServerRequest true "Server fields to update"
// @Success 200 {object} models.PatchServerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID patch_server
// @Router /v0/servers [patch]
func (s *HTTPNetworkScopedRequest) handlePatchServer(writer http.ResponseWriter, request *http.Request) {
	var req models.PatchServerRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	serverUUID, ok := getRequiredUUIDParam(writer, request, "server_id")
	if !ok {
		return
	}
	serverID := serverUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.ServerID = serverID
	}

	// Authorize before opening the write transaction. Read mutable fields again under its row lock.
	existingServer, ok := s.loadServerForNetwork(request.Context(), writer, serverUUID)
	if !ok {
		return
	}

	if err := s.requireServerPermissionForRecord(writer, auth.ActionWrite, existingServer); err != nil {
		return
	}

	result, err := s.executeServerPatchTransaction(request.Context(), serverUUID, req)
	if err != nil {
		if s.respondWithOperationError(writer, err) {
			return
		}
		if s.respondWithServerPatchTransactionError(writer, err) {
			return
		}
		if isNoRows(err) {
			respondWithError(writer, http.StatusNotFound, "Server not found")
			return
		}
		respondWithInternalError(writer, err, "Failed to patch server")
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.Add(events.ServerChangeLogFields(existingServer, &result.serverRecord)...)
	}

	s.queries.InvalidateServerStatusSnapshot(request.Context(), serverUUID)
	_ = s.metadataStore.DeleteServerMetadata(request.Context(), serverID)

	if result.configs != nil {
		s.publisher.ServerUpdated(
			s.networkID,
			&result.serverRecord,
			result.configs.Base,
			result.configs.Group,
			result.configs.Persistent,
			&result.previousServer,
		)
		if result.previousServer.State != result.serverRecord.State {
			oldStateProto := server.ConvertStateStringToProto(result.previousServer.State)
			newStateProto := server.ConvertStateStringToProto(result.serverRecord.State)
			s.publisher.ServerStateChanged(
				s.networkID,
				&result.serverRecord,
				result.configs.Base,
				result.configs.Group,
				result.configs.Persistent,
				oldStateProto,
				newStateProto,
			)
		}
	}

	respondWithJSON(writer, http.StatusOK, result.response)
}

func (s *HTTPNetworkScopedRequest) executeServerPatchTransaction(
	ctx context.Context,
	serverID pgtype.UUID,
	req models.PatchServerRequest,
) (serverPatchTransactionResult, error) {
	var result serverPatchTransactionResult
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		// Merge only after locking the latest row, so overlapping patches preserve omitted fields.
		existing, err := txQueries.GetServerForUpdate(ctx, serverID)
		if err != nil {
			return scopedLookupOperationError(err, "Server not found", "Failed to retrieve server")
		}
		payload, err := buildServerPatchPayload(existing, req)
		if err != nil {
			return err
		}
		result.previousServer = existing
		serverRecord, err := txQueries.PatchServerWithoutCacheInvalidation(ctx, db.PatchServerByNetworkParams{
			ID:         serverID,
			MinMemory:  payload.MinMemory,
			MaxMemory:  payload.MaxMemory,
			MaxPlayers: payload.MaxPlayers,
			Properties: payload.Properties,
			State:      payload.State,
			UpdatedAt:  currentTimestamptz(s.clock),
		})
		if err != nil {
			return serverPatchTransactionError{
				stage: serverPatchTransactionStagePatch,
				cause: err,
			}
		}
		result.serverRecord = serverRecord

		serverRow, err := txQueries.GetServerWithDetails(ctx, serverID)
		if err != nil {
			return serverPatchTransactionError{
				stage: serverPatchTransactionStageRetrieve,
				cause: err,
			}
		}

		summary, err := s.convertServerWithDetailsToSummary(
			ctx,
			db.GetServerWithDetailsRow(serverRow),
		)
		if err != nil {
			if event := wideevent.FromContext(ctx); event != nil {
				event.SetError("server_response_decode_failed", err.Error())
			}
			return serverPatchTransactionError{
				stage: serverPatchTransactionStageDecode,
				cause: err,
			}
		}
		result.response = models.PatchServerResponse{Server: summary}

		result.configs, err = server.FetchConfigs(ctx, txQueries, &serverRecord)
		if err != nil {
			return serverPatchTransactionError{
				stage: serverPatchTransactionStageConfig,
				cause: err,
			}
		}
		return s.recordServerWriteAuditEvent(ctx, txQueries, audit.ActionServersUpdate, &existing, &serverRecord)
	})
	return result, err
}

func (s *HTTPNetworkScopedRequest) respondWithServerPatchTransactionError(
	writer http.ResponseWriter,
	err error,
) bool {
	var transactionErr serverPatchTransactionError
	if !errors.As(err, &transactionErr) {
		return false
	}

	switch transactionErr.stage {
	case serverPatchTransactionStagePatch:
		if isNoRows(transactionErr.cause) {
			respondWithError(writer, http.StatusNotFound, "Server not found")
		} else {
			respondWithInternalError(writer, transactionErr.cause, "Failed to patch server")
		}
	case serverPatchTransactionStageRetrieve:
		respondWithInternalError(writer, transactionErr.cause, "Failed to retrieve server details")
	case serverPatchTransactionStageDecode:
		respondWithError(writer, http.StatusInternalServerError, "Failed to decode server data")
	case serverPatchTransactionStageConfig:
		respondWithInternalError(writer, transactionErr.cause, "Failed to fetch server configs")
	}
	return true
}
