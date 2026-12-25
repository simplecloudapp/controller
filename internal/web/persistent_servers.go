package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/logger"
	"controller-v2/internal/models"
	networkutil "controller-v2/internal/network/util"
	serverpkg "controller-v2/internal/server"
	"controller-v2/internal/wideevent"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

type persistentServerConversionError struct {
	cause   error
	message string
}

func (e persistentServerConversionError) Error() string {
	return e.cause.Error()
}

func (e persistentServerConversionError) Unwrap() error {
	return e.cause
}

type persistentServerMutationResult struct {
	persistentServer db.PersistentServer
	eventConfig      *pb.PersistentServerConfig
	response         models.UpdatePersistentServerResponse
}

// handleCreatePersistentServer godoc
// @Summary Create a new persistent server
// @Description Create a new persistent server for a network
// @Tags persistent-servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param request body models.CreatePersistentServerRequest true "Persistent server details"
// @Success 201 {object} models.CreatePersistentServerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID create_persistent_server
// @Router /v0/persistent-servers [post]
func (s *HTTPNetworkScopedRequest) handleCreatePersistentServer(writer http.ResponseWriter, request *http.Request) {

	var req models.CreatePersistentServerRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	writePayload, ok := s.buildPersistentServerWritePayload(request.Context(), writer, persistentServerCreateWriteInput(req))
	if !ok {
		return
	}

	var (
		persistentServer db.PersistentServer
		eventConfig      *pb.PersistentServerConfig
		response         models.CreatePersistentServerResponse
	)
	err := s.withNetworkTransaction(request.Context(), func(txQueries dbscope.NetworkQueries) error {
		if err := ensurePersistentServerNameAvailable(request.Context(), txQueries, writePayload.Name, pgtype.UUID{}); err != nil {
			return err
		}

		createdPersistentServer, err := txQueries.CreatePersistentServer(request.Context(), db.CreatePersistentServerParams{
			McNetworkID:     txQueries.NetworkID(),
			Name:            writePayload.Name,
			Type:            writePayload.Type,
			MinMemory:       writePayload.MinMemory,
			MaxMemory:       writePayload.MaxMemory,
			MaxPlayers:      writePayload.MaxPlayers,
			Priority:        writePayload.Priority,
			Tags:            writePayload.Tags,
			Properties:      writePayload.Properties,
			ServerhostID:    writePayload.ServerhostID,
			WorkflowsConfig: writePayload.WorkflowsConfig,
			SourceType:      writePayload.SourceType,
			BlueprintID:     writePayload.BlueprintID,
			Image:           writePayload.Image,
			Active:          writePayload.Active,
		})
		if err != nil {
			return err
		}
		persistentServer = createdPersistentServer

		if err := s.installPluginsOnNewPersistentServer(request.Context(), txQueries, persistentServer.ID, req.Plugins, req.PluginCollectionIDs); err != nil {
			return err
		}

		eventConfig, err = fetchPersistentServerEventConfig(request.Context(), txQueries, &persistentServer)
		if err != nil {
			return err
		}
		response, err = s.convertPersistentServerToResponse(persistentServer, 0)
		if err != nil {
			return persistentServerConversionError{
				cause:   err,
				message: "Failed to decode persistent server",
			}
		}
		return s.recordPersistentServerWriteAuditEvent(request.Context(), txQueries, audit.ActionPersistentServersCreate, nil, &persistentServer)
	})
	if err != nil {
		if s.respondWithPersistentServerConversionError(writer, err) {
			return
		}
		if s.respondWithOperationError(writer, err) {
			return
		}
		if s.respondWithServerNameConflict(writer, err, persistentServerNameResource) {
			return
		}
		respondWithInternalError(writer, err, "Failed to create persistent server")
		return
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.PersistentServerID = persistentServer.ID.String()
	}

	s.respondWithCreatedPersistentServer(request.Context(), writer, persistentServer, eventConfig, response)
}

func (s *HTTPNetworkScopedRequest) respondWithCreatedPersistentServer(
	ctx context.Context,
	writer http.ResponseWriter,
	persistentServer db.PersistentServer,
	eventConfig *pb.PersistentServerConfig,
	response models.CreatePersistentServerResponse,
) {
	s.publisher.PersistentServerCreated(s.networkID, &persistentServer, eventConfig)

	response.PlayerCount = s.bestEffortPersistentServerPlayerCount(ctx, persistentServer.ID)

	respondWithJSON(writer, http.StatusCreated, response)
}

// handleUpdatePersistentServer godoc
// @Summary Update a persistent server
// @Description Update an existing persistent server
// @Tags persistent-servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param persistent_server_id query string true "Persistent Server ID"
// @Param request body models.UpdatePersistentServerRequest true "Persistent server details"
// @Success 200 {object} models.UpdatePersistentServerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_persistent_server
// @Router /v0/persistent-servers [put]
func (s *HTTPNetworkScopedRequest) handleUpdatePersistentServer(writer http.ResponseWriter, request *http.Request) {

	var req models.UpdatePersistentServerRequest
	if !readJSONBodyAllowUnknownFields(writer, request, &req) {
		return
	}

	persistentServerUUID, ok := getRequiredUUIDParam(writer, request, "persistent_server_id")
	if !ok {
		return
	}
	persistentServerID := persistentServerUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.PersistentServerID = persistentServerID
	}

	existingPersistentServer, ok := s.loadPersistentServerForNetwork(request.Context(), writer, persistentServerUUID)
	if !ok {
		return
	}

	writePayload, ok := s.buildPersistentServerWritePayload(
		request.Context(),
		writer,
		persistentServerUpdateWriteInput(req, existingPersistentServer.Name),
	)
	if !ok {
		return
	}

	playerCount, ok := s.requirePersistentServerPlayerCount(request.Context(), writer, persistentServerUUID)
	if !ok {
		return
	}

	result, err := s.executePersistentServerUpdate(
		request.Context(),
		persistentServerUUID,
		*writePayload,
		playerCount,
	)
	if err != nil {
		if s.respondWithPersistentServerConversionError(writer, err) {
			return
		}
		if s.respondWithOperationError(writer, err) {
			return
		}
		if isNoRows(err) {
			respondWithError(writer, http.StatusNotFound, "Persistent server not found")
			return
		}
		if s.respondWithServerNameConflict(writer, err, persistentServerNameResource) {
			return
		}
		respondWithInternalError(writer, err, "Failed to update persistent server")
		return
	}

	s.publisher.PersistentServerUpdated(s.networkID, &result.persistentServer, result.eventConfig)

	respondWithJSON(writer, http.StatusOK, result.response)
}

func (s *HTTPNetworkScopedRequest) executePersistentServerUpdate(
	ctx context.Context,
	persistentServerID pgtype.UUID,
	payload persistentServerWritePayload,
	playerCount int,
) (persistentServerMutationResult, error) {
	var result persistentServerMutationResult
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		// Lock the row so the audit event compares against what is replaced.
		existing, err := txQueries.GetPersistentServerForUpdate(ctx, persistentServerID)
		if err != nil {
			return err
		}
		if err := ensurePersistentServerNameAvailable(ctx, txQueries, payload.Name, persistentServerID); err != nil {
			return err
		}

		updatedPersistentServer, err := txQueries.UpdatePersistentServer(
			ctx,
			persistentServerUpdateParams(persistentServerID, payload),
		)
		if err != nil {
			return err
		}
		result.persistentServer = updatedPersistentServer
		result.eventConfig, err = fetchPersistentServerEventConfig(ctx, txQueries, &result.persistentServer)
		if err != nil {
			return err
		}
		result.response, err = s.convertPersistentServerToUpdateResponse(result.persistentServer, playerCount)
		if err != nil {
			return persistentServerConversionError{
				cause:   err,
				message: "Failed to decode persistent server",
			}
		}
		return s.recordPersistentServerWriteAuditEvent(ctx, txQueries, audit.ActionPersistentServersUpdate, &existing, &result.persistentServer)
	})
	return result, err
}

func persistentServerUpdateParams(
	persistentServerID pgtype.UUID,
	payload persistentServerWritePayload,
) db.UpdatePersistentServerByNetworkParams {
	return db.UpdatePersistentServerByNetworkParams{
		ID:              persistentServerID,
		Name:            payload.Name,
		Type:            payload.Type,
		MinMemory:       payload.MinMemory,
		MaxMemory:       payload.MaxMemory,
		MaxPlayers:      payload.MaxPlayers,
		Priority:        payload.Priority,
		Tags:            payload.Tags,
		Properties:      payload.Properties,
		ServerhostID:    payload.ServerhostID,
		WorkflowsConfig: payload.WorkflowsConfig,
		SourceType:      payload.SourceType,
		BlueprintID:     payload.BlueprintID,
		Image:           payload.Image,
		Active:          payload.Active,
	}
}

// handlePatchPersistentServer godoc
// @Summary Partially update a persistent server
// @Description Partially update an existing persistent server
// @Tags persistent-servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param persistent_server_id query string true "Persistent Server ID"
// @Param request body models.PatchPersistentServerRequest true "Persistent server fields to update"
// @Success 200 {object} models.UpdatePersistentServerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID patch_persistent_server
// @Router /v0/persistent-servers [patch]
func (s *HTTPNetworkScopedRequest) handlePatchPersistentServer(writer http.ResponseWriter, request *http.Request) {

	var req models.PatchPersistentServerRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	persistentServerUUID, ok := getRequiredUUIDParam(writer, request, "persistent_server_id")
	if !ok {
		return
	}
	persistentServerID := persistentServerUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.PersistentServerID = persistentServerID
	}

	existingPersistentServer, ok := s.loadPersistentServerForNetwork(request.Context(), writer, persistentServerUUID)
	if !ok {
		return
	}

	writePayload, ok := s.preparePersistentServerPatch(
		request.Context(),
		writer,
		persistentServerUUID,
		*existingPersistentServer,
		req,
	)
	if !ok {
		return
	}

	playerCount, ok := s.requirePersistentServerPlayerCount(request.Context(), writer, persistentServerUUID)
	if !ok {
		return
	}

	result, err := s.executePersistentServerPatch(
		request.Context(),
		persistentServerUUID,
		*writePayload,
		playerCount,
	)
	if err != nil {
		if s.respondWithPersistentServerConversionError(writer, err) {
			return
		}
		if isNoRows(err) {
			respondWithError(writer, http.StatusNotFound, "Persistent server not found")
			return
		}
		if s.respondWithServerNameConflict(writer, err, persistentServerNameResource) {
			return
		}
		respondWithInternalError(writer, err, "Failed to patch persistent server")
		return
	}

	s.publisher.PersistentServerUpdated(s.networkID, &result.persistentServer, result.eventConfig)

	respondWithJSON(writer, http.StatusOK, result.response)
}

func (s *HTTPNetworkScopedRequest) preparePersistentServerPatch(
	ctx context.Context,
	writer http.ResponseWriter,
	persistentServerID pgtype.UUID,
	existing db.PersistentServer,
	req models.PatchPersistentServerRequest,
) (*persistentServerWritePayload, bool) {
	decision, err := buildPersistentServerPatchDecision(existing, req)
	if err != nil {
		s.respondWithPersistentServerPatchDecisionError(writer, err)
		return nil, false
	}

	if decision.blueprintIDToLoad.Valid {
		if _, ok := s.loadBlueprintForNetwork(ctx, writer, decision.blueprintIDToLoad); !ok {
			return nil, false
		}
	}

	hostDecision, err := decision.afterBlueprint()
	if err != nil {
		s.respondWithPersistentServerPatchDecisionError(writer, err)
		return nil, false
	}
	if hostDecision.serverhostIDToLoad.Valid {
		if _, ok := s.loadServerhostForNetwork(ctx, writer, hostDecision.serverhostIDToLoad); !ok {
			return nil, false
		}
	}

	payload := hostDecision.complete()
	if req.Name != nil {
		if err := ensurePersistentServerNameAvailable(
			ctx,
			s.queries,
			payload.Name,
			persistentServerID,
		); err != nil {
			if !s.respondWithOperationError(writer, err) {
				respondWithInternalError(writer, err, "Failed to validate server name")
			}
			return nil, false
		}
	}
	return payload, true
}

func (s *HTTPNetworkScopedRequest) executePersistentServerPatch(
	ctx context.Context,
	persistentServerID pgtype.UUID,
	payload persistentServerWritePayload,
	playerCount int,
) (persistentServerMutationResult, error) {
	var result persistentServerMutationResult
	err := s.withNetworkTransaction(ctx, func(txQueries dbscope.NetworkQueries) error {
		// Lock the row so the audit event compares against what is patched.
		existing, err := txQueries.GetPersistentServerForUpdate(ctx, persistentServerID)
		if err != nil {
			return err
		}
		updatedPersistentServer, err := txQueries.PatchPersistentServer(ctx, db.PatchPersistentServerByNetworkParams{
			ID:              persistentServerID,
			Name:            payload.Name,
			Type:            payload.Type,
			MinMemory:       payload.MinMemory,
			MaxMemory:       payload.MaxMemory,
			MaxPlayers:      payload.MaxPlayers,
			Priority:        payload.Priority,
			Tags:            payload.Tags,
			Properties:      payload.Properties,
			ServerhostID:    payload.ServerhostID,
			WorkflowsConfig: payload.WorkflowsConfig,
			SourceType:      payload.SourceType,
			BlueprintID:     payload.BlueprintID,
			Image:           payload.Image,
			Active:          payload.Active,
			UpdatedAt:       currentTimestamptz(s.clock),
		})
		if err != nil {
			return err
		}
		result.persistentServer = updatedPersistentServer
		result.eventConfig, err = fetchPersistentServerEventConfig(ctx, txQueries, &result.persistentServer)
		if err != nil {
			return err
		}
		result.response, err = s.convertPersistentServerToUpdateResponse(result.persistentServer, playerCount)
		if err != nil {
			return persistentServerConversionError{
				cause:   err,
				message: "Failed to decode persistent server",
			}
		}
		return s.recordPersistentServerWriteAuditEvent(ctx, txQueries, audit.ActionPersistentServersUpdate, &existing, &result.persistentServer)
	})
	return result, err
}

func (s *HTTPNetworkScopedRequest) respondWithPersistentServerPatchDecisionError(
	writer http.ResponseWriter,
	err error,
) {
	if !s.respondWithOperationError(writer, err) {
		respondWithInternalError(writer, err, "Failed to build persistent server patch")
	}
}

// handleListPersistentServers godoc
// @Summary List persistent servers
// @Description Get a list of persistent servers for a network
// @Tags persistent-servers
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param persistent_server_id query string false "Filter by persistent server ID(s), comma-separated"
// @Param name query string false "Filter by exact name(s), comma-separated"
// @Param type query string false "Filter by type(s), comma-separated (SERVER, PROXY)"
// @Param tags query string false "Filter by tag(s), comma-separated; matches any tag"
// @Param active query bool false "Filter by active status (true/false)"
// @Param source_type query string false "Filter by source type(s), comma-separated (blueprint, image)"
// @Param blueprint_id query string false "Filter by blueprint ID(s), comma-separated"
// @Param serverhost_id query string false "Filter by serverhost ID(s), comma-separated"
// @Param limit query int false "Maximum number of results (1-500)"
// @Param offset query int false "Number of results to skip; requires limit" default(0)
// @Success 200 {object} models.ListPersistentServersResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_persistent_servers
// @Router /v0/persistent-servers [get]
func (s *HTTPNetworkScopedRequest) handleListPersistentServers(writer http.ResponseWriter, request *http.Request) {

	filter, err := s.requireListPermission(writer, auth.ResourcePersistentServers, auth.ActionRead)
	if err != nil {
		return
	}
	filters, parseErr := parsePersistentServerListFilters(request)
	if parseErr != nil {
		respondWithError(writer, http.StatusBadRequest, parseErr.Error())
		return
	}

	var allowedIDs []pgtype.UUID
	if !filter.AllowAll {
		parsedIDs, parseErr := parsePersistentServerPermissionIDs(filter.AllowedIDs)
		if parseErr != nil {
			respondWithInternalError(writer, parseErr, "Invalid persistent server permission scope")
			return
		}
		allowedIDs = parsedIDs
		// No allowed IDs means no accessible resources for this principal.
		if len(allowedIDs) == 0 {
			empty := models.ListPersistentServersResponse{
				PersistentServers: []models.PersistentServerSummary{},
				Count:             0,
			}
			respondWithJSON(writer, http.StatusOK, empty)
			return
		}
	}

	listParams := persistentServerListParams(filters, filter.AllowAll, allowedIDs)
	persistentServers, err := s.queries.ListPersistentServersWithFilters(request.Context(), listParams)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve persistent servers")
		return
	}

	playerCountsByPersistentServerID, err := s.loadPlayerCountsByPersistentServerID(
		request.Context(),
		persistentServerIDsFromPersistentServers(persistentServers),
	)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve persistent server player counts")
		return
	}

	persistentServerList := make([]models.PersistentServerSummary, 0, len(persistentServers))
	for _, persistentServer := range persistentServers {
		summary, convertErr := s.convertPersistentServerToSummary(
			persistentServer,
			playerCountsByPersistentServerID[persistentServer.ID.String()],
		)
		if convertErr != nil {
			respondWithInternalError(writer, convertErr, "Failed to decode persistent server")
			return
		}
		persistentServerList = append(persistentServerList, summary)
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		count := len(persistentServerList)
		event.ResultCount = &count
	}

	response := models.ListPersistentServersResponse{
		PersistentServers: persistentServerList,
		Count:             len(persistentServerList),
	}

	respondWithJSON(writer, http.StatusOK, response)
}

func persistentServerListParams(
	filters persistentServerListFilters,
	allowAll bool,
	allowedIDs []pgtype.UUID,
) db.ListPersistentServersWithFiltersParams {
	return db.ListPersistentServersWithFiltersParams{
		PersistentServerIds: filters.PersistentServerIDs,
		Names:               filters.Names,
		Types:               filters.Types,
		Tags:                filters.Tags,
		ActiveSet:           filters.ActiveSet,
		Active:              filters.Active,
		SourceTypes:         filters.SourceTypes,
		BlueprintIds:        filters.BlueprintIDs,
		ServerhostIds:       filters.ServerhostIDs,
		AllowAll:            allowAll,
		AllowedIds:          allowedIDs,
		LimitEnabled:        filters.Pagination.Enabled,
		PageLimit:           filters.Pagination.Limit,
		PageOffset:          filters.Pagination.Offset,
	}
}

func parsePersistentServerPermissionIDs(rawIDs []string) ([]pgtype.UUID, error) {
	return parseUUIDStringList(rawIDs)
}

func persistentServerIDsFromPersistentServers(persistentServers []db.PersistentServer) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(persistentServers))
	for _, persistentServer := range persistentServers {
		ids = append(ids, persistentServer.ID)
	}
	return ids
}

func (s *HTTPNetworkScopedRequest) requirePersistentServerPlayerCount(
	ctx context.Context,
	writer http.ResponseWriter,
	persistentServerID pgtype.UUID,
) (int, bool) {
	playerCount, err := s.persistentServerPlayerCount(ctx, persistentServerID)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve persistent server player count")
		return 0, false
	}
	return playerCount, true
}

func (s *HTTPNetworkScopedRequest) bestEffortPersistentServerPlayerCount(
	ctx context.Context,
	persistentServerID pgtype.UUID,
) int {
	playerCount, err := s.persistentServerPlayerCount(ctx, persistentServerID)
	if err != nil {
		if event := wideevent.FromContext(ctx); event != nil {
			event.Add(zap.NamedError("player_count_enrichment_error", err))
		} else {
			logger.Warn(
				"persistent server player count enrichment failed",
				zap.String("network_id", s.networkID),
				zap.String("persistent_server_id", persistentServerID.String()),
				zap.Error(err),
			)
		}
		return 0
	}
	return playerCount
}

func (s *HTTPNetworkScopedRequest) persistentServerPlayerCount(
	ctx context.Context,
	persistentServerID pgtype.UUID,
) (int, error) {
	playerCountsByPersistentServerID, err := s.loadPlayerCountsByPersistentServerID(ctx, []pgtype.UUID{persistentServerID})
	if err != nil {
		return 0, err
	}
	return playerCountsByPersistentServerID[persistentServerID.String()], nil
}

func (s *HTTPNetworkScopedRequest) loadPlayerCountsByPersistentServerID(
	ctx context.Context,
	persistentServerIDs []pgtype.UUID,
) (map[string]int, error) {
	counts := make(map[string]int, len(persistentServerIDs))
	if len(persistentServerIDs) == 0 {
		return counts, nil
	}

	servers, err := s.queries.ListActiveServersForPersistentServerPlayerCount(ctx, persistentServerIDs, []string{
		networkutil.ServerStateAvailable,
		networkutil.ServerStateIngame,
	})
	if err != nil {
		return nil, err
	}

	return loadPersistentServerPlayerCountsFromMetrics(ctx, s.metricsStore, servers, currentTime(s.clock))
}

func loadPersistentServerPlayerCountsFromMetrics(
	ctx context.Context,
	store cache.MetricsStore,
	servers []db.ListActiveServersForPersistentServerPlayerCountRow,
	now time.Time,
) (map[string]int, error) {
	serverIDs := make([]string, 0, len(servers))
	persistentServerIDsByServerID := make(map[string]string, len(servers))
	for _, server := range servers {
		serverID := server.ID.String()
		serverIDs = append(serverIDs, serverID)
		persistentServerIDsByServerID[serverID] = server.PersistentServerID.String()
	}

	metricsByServerID, err := store.GetBulkServerMetrics(ctx, serverIDs)
	if err != nil {
		return nil, fmt.Errorf("get metrics for persistent servers: %w", err)
	}
	counts := make(map[string]int)

	for serverID, metrics := range metricsByServerID {
		if !metricsAreFresh(metrics, now) || metrics.PlayerCount <= 0 {
			continue
		}
		persistentServerID, ok := persistentServerIDsByServerID[serverID]
		if !ok {
			continue
		}
		counts[persistentServerID] += int(metrics.PlayerCount)
	}

	return counts, nil
}

// handleDeletePersistentServer godoc
// @Summary Delete a persistent server
// @Description Delete an existing persistent server
// @Tags persistent-servers
// @Param X-Network-ID header string true "Network ID"
// @Param persistent_server_id query string true "Persistent Server ID"
// @Success 200 {object} models.DeletePersistentServerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_persistent_server
// @Router /v0/persistent-servers [delete]
func (s *HTTPNetworkScopedRequest) handleDeletePersistentServer(writer http.ResponseWriter, request *http.Request) {

	persistentServerUUID, ok := getRequiredUUIDParam(writer, request, "persistent_server_id")
	if !ok {
		return
	}
	persistentServerID := persistentServerUUID.String()

	if event := wideevent.FromContext(request.Context()); event != nil {
		event.PersistentServerID = persistentServerID
	}

	var (
		persistentServer db.PersistentServer
		eventConfig      *pb.PersistentServerConfig
		loadErr          error
	)
	err := s.withNetworkTransaction(request.Context(), func(txQueries dbscope.NetworkQueries) error {
		loadedPersistentServer, err := txQueries.GetPersistentServerForUpdate(request.Context(), persistentServerUUID)
		if err != nil {
			loadErr = err
			return err
		}
		persistentServer = loadedPersistentServer

		eventConfig, err = fetchPersistentServerEventConfig(request.Context(), txQueries, &persistentServer)
		if err != nil {
			return err
		}
		deletedRows, err := txQueries.DeletePersistentServer(request.Context(), persistentServerUUID)
		if err != nil {
			return err
		}
		if deletedRows == 0 {
			loadErr = pgx.ErrNoRows
			return loadErr
		}
		return s.recordPersistentServerWriteAuditEvent(request.Context(), txQueries, audit.ActionPersistentServersDelete, &persistentServer, nil)
	})
	if err != nil {
		if s.respondWithPersistentServerLoadError(writer, loadErr) {
			return
		}
		if s.respondWithPersistentServerConversionError(writer, err) {
			return
		}
		respondWithInternalError(writer, err, "Failed to delete persistent server")
		return
	}

	s.publisher.PersistentServerDeleted(s.networkID, &persistentServer, persistentServer.Name, eventConfig)

	response := models.DeletePersistentServerResponse{
		PersistentServerID: persistentServer.ID.String(),
		Name:               persistentServer.Name,
		Message:            "Persistent server deleted successfully",
	}

	respondWithJSON(writer, http.StatusOK, response)
}

func fetchPersistentServerEventConfig(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	persistentServer *db.PersistentServer,
) (*pb.PersistentServerConfig, error) {
	config, err := serverpkg.FetchAndConvertPersistentServerConfig(
		context.WithoutCancel(ctx),
		queries,
		nil,
		persistentServer,
	)
	if err != nil {
		return nil, persistentServerConversionError{
			cause:   err,
			message: "Failed to convert persistent server config",
		}
	}
	return config, nil
}

func (s *HTTPNetworkScopedRequest) respondWithPersistentServerConversionError(
	writer http.ResponseWriter,
	err error,
) bool {
	var conversionErr persistentServerConversionError
	if !errors.As(err, &conversionErr) {
		return false
	}
	respondWithInternalError(writer, conversionErr.cause, conversionErr.message)
	return true
}

func (s *HTTPNetworkScopedRequest) respondWithPersistentServerLoadError(
	writer http.ResponseWriter,
	err error,
) bool {
	if err == nil {
		return false
	}
	if isNoRows(err) {
		respondWithError(writer, http.StatusNotFound, "Persistent server not found")
		return true
	}
	respondWithInternalError(writer, err, "Failed to retrieve persistent server")
	return true
}

// handleExecutePersistentServerWorkflow godoc
// @Summary Execute a manual workflow for all running servers of a persistent server
// @Description Execute a configured manual workflow for all eligible running servers of a persistent server
// @Tags persistent-servers
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param persistent_server_id query string true "Persistent Server ID"
// @Param request body models.ExecuteManualWorkflowRequest true "Manual workflow execution request"
// @Success 200 {object} models.ExecutePersistentServerWorkflowResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID execute_persistent_server_workflow
// @Router /v0/persistent-servers/workflows/manual [post]
func (s *HTTPNetworkScopedRequest) handleExecutePersistentServerWorkflow(writer http.ResponseWriter, request *http.Request) {
	persistentServerUUID, ok := getRequiredUUIDParam(writer, request, "persistent_server_id")
	if !ok {
		return
	}
	persistentServerID := persistentServerUUID.String()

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
		event.PersistentServerID = persistentServerID
	}

	// Record once the request is valid, before any workflow request is
	// dispatched: the event means the request was accepted.
	recordAccepted := func(persistentServer db.PersistentServer) error {
		return s.recordAuditEvent(request.Context(), s.queries, persistentServerWorkflowAuditDraft(persistentServer, req.WorkflowID))
	}
	result, err := s.manualWorkflowService.ExecuteForPersistentServer(
		request.Context(),
		s.scope,
		persistentServerID,
		req.WorkflowID,
		recordAccepted,
	)
	if errors.Is(err, errAuditRecordFailed) {
		respondWithInternalError(writer, err, "Failed to execute manual workflow")
		return
	}
	if err != nil {
		status, message := mapManualWorkflowError(err)
		respondWithError(writer, status, message)
		return
	}

	response := models.ExecutePersistentServerWorkflowResponse{
		PersistentServerID: persistentServerID,
		WorkflowID:         req.WorkflowID,
		TotalServers:       result.TotalServers,
		SucceededServerIDs: result.SucceededServerIDs,
		FailedServers:      mapManualWorkflowFailures(result.FailedServers),
		SkippedServerIDs:   result.SkippedServerIDs,
		Message:            "Manual workflow execution completed",
	}
	respondWithJSON(writer, http.StatusOK, response)
}

func (s *HTTPNetworkScopedRequest) convertPersistentServerToResponse(
	persistentServer db.PersistentServer,
	playerCount int,
) (models.CreatePersistentServerResponse, error) {
	var properties map[string]interface{}
	var workflowsConfig models.WorkflowsConfig

	if err := json.Unmarshal(persistentServer.Properties, &properties); err != nil {
		return models.CreatePersistentServerResponse{}, err
	}
	if err := json.Unmarshal(persistentServer.WorkflowsConfig, &workflowsConfig); err != nil {
		return models.CreatePersistentServerResponse{}, err
	}

	var source models.SourceConfig
	source.Type = persistentServer.SourceType

	if persistentServer.BlueprintID.Valid {
		id := persistentServer.BlueprintID.String()
		source.Blueprint = &id
	}

	if persistentServer.Image.Valid {
		source.Image = &persistentServer.Image.String
	}

	var serverhostID *string
	if persistentServer.ServerhostID.Valid {
		id := persistentServer.ServerhostID.String()
		serverhostID = &id
	}
	return models.CreatePersistentServerResponse{
		PersistentServerID: persistentServer.ID.String(),
		Name:               persistentServer.Name,
		Type:               persistentServer.Type,
		MinMemory:          int(persistentServer.MinMemory),
		MaxMemory:          int(persistentServer.MaxMemory),
		MaxPlayers:         int(persistentServer.MaxPlayers),
		Priority:           int(persistentServer.Priority),
		Tags:               persistentServer.Tags,
		Properties:         properties,
		ServerhostID:       serverhostID,
		Workflows:          workflowsConfig,
		Source:             source,
		PlayerCount:        playerCount,
		Active:             persistentServer.Active,
		CreatedAt:          formatTimestamptz(persistentServer.CreatedAt),
		UpdatedAt:          formatTimestamptz(persistentServer.UpdatedAt),
	}, nil
}

func (s *HTTPNetworkScopedRequest) convertPersistentServerToUpdateResponse(
	persistentServer db.PersistentServer,
	playerCount int,
) (models.UpdatePersistentServerResponse, error) {
	var properties map[string]interface{}
	var workflowsConfig models.WorkflowsConfig

	if err := json.Unmarshal(persistentServer.Properties, &properties); err != nil {
		return models.UpdatePersistentServerResponse{}, err
	}
	if err := json.Unmarshal(persistentServer.WorkflowsConfig, &workflowsConfig); err != nil {
		return models.UpdatePersistentServerResponse{}, err
	}

	var source models.SourceConfig
	source.Type = persistentServer.SourceType

	if persistentServer.BlueprintID.Valid {
		id := persistentServer.BlueprintID.String()
		source.Blueprint = &id
	}

	if persistentServer.Image.Valid {
		source.Image = &persistentServer.Image.String
	}

	var serverhostID *string
	if persistentServer.ServerhostID.Valid {
		id := persistentServer.ServerhostID.String()
		serverhostID = &id
	}
	return models.UpdatePersistentServerResponse{
		PersistentServerID: persistentServer.ID.String(),
		Name:               persistentServer.Name,
		Type:               persistentServer.Type,
		MinMemory:          int(persistentServer.MinMemory),
		MaxMemory:          int(persistentServer.MaxMemory),
		MaxPlayers:         int(persistentServer.MaxPlayers),
		Priority:           int(persistentServer.Priority),
		Tags:               persistentServer.Tags,
		Properties:         properties,
		ServerhostID:       serverhostID,
		Workflows:          workflowsConfig,
		Source:             source,
		PlayerCount:        playerCount,
		Active:             persistentServer.Active,
		CreatedAt:          formatTimestamptz(persistentServer.CreatedAt),
		UpdatedAt:          formatTimestamptz(persistentServer.UpdatedAt),
	}, nil
}

func (s *HTTPNetworkScopedRequest) convertPersistentServerToSummary(
	persistentServer db.PersistentServer,
	playerCount int,
) (models.PersistentServerSummary, error) {
	var properties map[string]interface{}
	var workflowsConfig models.WorkflowsConfig

	if err := json.Unmarshal(persistentServer.Properties, &properties); err != nil {
		return models.PersistentServerSummary{}, err
	}
	if err := json.Unmarshal(persistentServer.WorkflowsConfig, &workflowsConfig); err != nil {
		return models.PersistentServerSummary{}, err
	}

	var source models.SourceConfig
	source.Type = persistentServer.SourceType

	if persistentServer.BlueprintID.Valid {
		id := persistentServer.BlueprintID.String()
		source.Blueprint = &id
	}

	if persistentServer.Image.Valid {
		source.Image = &persistentServer.Image.String
	}

	var serverhostID *string
	if persistentServer.ServerhostID.Valid {
		id := persistentServer.ServerhostID.String()
		serverhostID = &id
	}
	return models.PersistentServerSummary{
		PersistentServerID: persistentServer.ID.String(),
		Name:               persistentServer.Name,
		Type:               persistentServer.Type,
		MinMemory:          int(persistentServer.MinMemory),
		MaxMemory:          int(persistentServer.MaxMemory),
		MaxPlayers:         int(persistentServer.MaxPlayers),
		Priority:           int(persistentServer.Priority),
		Tags:               persistentServer.Tags,
		Properties:         properties,
		ServerhostID:       serverhostID,
		Workflows:          workflowsConfig,
		Source:             source,
		PlayerCount:        playerCount,
		Active:             persistentServer.Active,
		CreatedAt:          formatTimestamptz(persistentServer.CreatedAt),
		UpdatedAt:          formatTimestamptz(persistentServer.UpdatedAt),
	}, nil
}
