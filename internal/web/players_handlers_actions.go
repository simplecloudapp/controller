package web

import (
	"context"
	"controller-v2/internal/logger"
	"controller-v2/internal/models"
	"controller-v2/internal/player"
	"controller-v2/internal/wideevent"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	adventurev1 "buf.build/gen/go/simplecloud/adventure/protocolbuffers/go"
	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"go.uber.org/zap"
)

// handleKickPlayer godoc
// @Summary Kick a player
// @Description Kick a player from the network
// @Tags players
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID"
// @Param request body models.KickPlayerRequest true "Kick reason"
// @Success 200 {object} models.KickPlayerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID kick_player
// @Router /v0/players/kick [post]
func (s *HTTPNetworkScopedRequest) handleKickPlayer(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredValidatedQueryParam(writer, request, "player_id", IsValidUUID, "player_id must be a valid UUID")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	// Check if player is online
	if !s.playerService.IsPlayerOnline(request.Context(), s.networkID, playerID) {
		respondWithError(writer, http.StatusNotFound, "Player is not online")
		return
	}

	var req models.KickPlayerRequest
	if !readOptionalJSONBody(writer, request, &req) {
		return
	}

	// Load the player before the kick: their server name lives in their online
	// presence, which the proxy's disconnect report removes once the kick is done.
	kickedPlayerConfig := s.loadKickedPlayerConfig(request.Context(), playerID)

	// Build kick request
	kickReq := &playerv2.KickPlayerRequest{
		PlayerId: playerID,
	}

	// Only set reason if provided
	if req.Reason != "" {
		reasonJSON := req.Reason
		// If the reason is not already valid Adventure JSON, wrap it as a text component
		if !json.Valid([]byte(req.Reason)) {
			escaped, _ := json.Marshal(req.Reason)
			reasonJSON = fmt.Sprintf(`{"text":%s}`, string(escaped))
		}
		kickReq.Reason = &adventurev1.AdventureComponent{
			Json: reasonJSON,
		}
	}

	// Send NATS request to proxy
	subject := fmt.Sprintf("%s.player.%s.kick", s.networkID, playerID)
	var resp playerv2.KickPlayerResponse
	err := player.RequestFromProxy(request.Context(), s.natsManager, subject, kickReq, &resp)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to send kick request: "+err.Error())
		return
	}

	response := models.KickPlayerResponse{
		Success:  resp.Success,
		PlayerID: playerID,
		Message:  "Kick request processed",
	}
	if !resp.Success {
		response.Message = "Kick request failed"
	}

	// The kick event covers kicks requested through this API. Kicks that a proxy
	// decides on its own, or that a client sends to the proxy over NATS, publish none.
	if resp.Success {
		s.publisher.PlayerKick(s.networkID, playerID, kickReq.Reason, kickedPlayerConfig)
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// loadKickedPlayerConfig returns the player for the kick event, or nil when the
// lookup fails. A failed lookup only leaves the event without player details,
// so the kick goes ahead.
func (s *HTTPNetworkScopedRequest) loadKickedPlayerConfig(ctx context.Context, playerID string) *playerv2.PlayerConfig {
	kickedPlayer, err := s.playerService.GetPlayer(ctx, s.networkID, playerID)
	if err != nil {
		if event := wideevent.FromContext(ctx); event != nil {
			event.Add(zap.NamedError("kick_event_enrichment_error", err))
		} else {
			logger.Warn(
				"kick event player enrichment failed",
				zap.String("network_id", s.networkID),
				zap.String("player_id", playerID),
				zap.Error(err),
			)
		}
		return nil
	}
	return kickedPlayer.EventConfig()
}

// handleConnectPlayer godoc
// @Summary Connect player to server
// @Description Connect a player to a server by ID or cloud name, to a server of a group, or to a persistent server. The controller resolves the target to one server and sends the proxy its server ID.
// @Description A target that exists but has no game server in state AVAILABLE answers 200 with result NO_SERVER_AVAILABLE. An unknown target answers 404. Full servers are not skipped.
// @Tags players
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID"
// @Param request body models.ConnectPlayerRequest true "Connection target"
// @Success 200 {object} models.ConnectPlayerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Failure 409 {object} models.ErrorResponse "Ambiguous server name"
// @Security BearerAuth
// @Security NetworkCredential
// @ID connect_player
// @Router /v0/players/connect [post]
func (s *HTTPNetworkScopedRequest) handleConnectPlayer(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredValidatedQueryParam(writer, request, "player_id", IsValidUUID, "player_id must be a valid UUID")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	// Check if player is online
	if !s.playerService.IsPlayerOnline(request.Context(), s.networkID, playerID) {
		respondWithError(writer, http.StatusNotFound, "Player is not online")
		return
	}

	var req models.ConnectPlayerRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	target, err := parseConnectTarget(req)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, err.Error())
		return
	}

	resolver := player.NewConnectResolver(s.queries, s.metricsStore, currentTime(s.clock))
	destination, err := resolver.Resolve(request.Context(), target)
	if err != nil {
		respondWithConnectResolveError(writer, err)
		return
	}

	connector := player.NewConnector(s.networkID, s.natsManager)
	outcome, err := connector.Connect(request.Context(), playerID, destination)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to send connect request: "+err.Error())
		return
	}

	response := buildConnectPlayerResponse(playerID, outcome)
	respondWithJSON(writer, http.StatusOK, response)
}

// connectTargetField is a request field that names a connect target.
type connectTargetField struct {
	name  string
	value *string
	parse connectTargetParser
}

// connectTargetParser turns the value of the request field fieldName into a
// target, with an error that describes an invalid value. Every parser gets
// the request's selectionMode, so one table can hold them all; only the group
// targets use it.
type connectTargetParser func(fieldName string, value string, selectionMode playerv2.ServerSelectionMode) (player.ConnectTarget, error)

// listConnectTargetFields returns every target field of request. Adding a
// target means adding its field here, with its parse function.
func listConnectTargetFields(request models.ConnectPlayerRequest) []connectTargetField {
	return []connectTargetField{
		{name: "server_id", value: request.ServerID, parse: parseServerTarget},
		{name: "server_name", value: request.ServerName, parse: parseServerNameTarget},
		{name: "server_group_id", value: request.ServerGroupID, parse: parseServerGroupTarget},
		{name: "server_group_name", value: request.ServerGroupName, parse: parseServerGroupNameTarget},
		{name: "persistent_server_id", value: request.PersistentServerID, parse: parsePersistentServerTarget},
	}
}

// parseConnectTarget returns the one target request names. Its errors
// describe the invalid request. selection_mode must be known even when the
// target is not a group.
func parseConnectTarget(request models.ConnectPlayerRequest) (player.ConnectTarget, error) {
	selectionMode, isKnownSelectionMode := parseSelectionMode(request.SelectionMode)
	if !isKnownSelectionMode {
		return nil, errors.New("selection_mode must be one of RANDOM, MIN_PLAYERS, MAX_PLAYERS, FIRST")
	}
	fields := listConnectTargetFields(request)

	var setFields []connectTargetField
	var fieldNames []string
	for _, field := range fields {
		fieldNames = append(fieldNames, field.name)
		if field.value != nil {
			setFields = append(setFields, field)
		}
	}
	if len(setFields) != 1 {
		fieldList := strings.Join(fieldNames, ", ")
		message := "Exactly one of " + fieldList + " must be specified"
		return nil, errors.New(message)
	}

	setField := setFields[0]
	return setField.parse(setField.name, *setField.value, selectionMode)
}

func parseServerTarget(fieldName string, value string, _ playerv2.ServerSelectionMode) (player.ConnectTarget, error) {
	serverID, err := parseUUID(value)
	if err != nil {
		return nil, errors.New(fieldName + " must be a valid UUID")
	}
	target := player.ServerTarget{ID: serverID}
	return target, nil
}

func parseServerNameTarget(fieldName string, value string, _ playerv2.ServerSelectionMode) (player.ConnectTarget, error) {
	if value == "" {
		return nil, errors.New(fieldName + " must not be empty")
	}
	target := player.ServerNameTarget{Name: value}
	return target, nil
}

func parseServerGroupTarget(
	fieldName string,
	value string,
	selectionMode playerv2.ServerSelectionMode,
) (player.ConnectTarget, error) {
	serverGroupID, err := parseUUID(value)
	if err != nil {
		return nil, errors.New(fieldName + " must be a valid UUID")
	}
	target := player.ServerGroupTarget{ID: serverGroupID, SelectionMode: selectionMode}
	return target, nil
}

func parseServerGroupNameTarget(
	fieldName string,
	value string,
	selectionMode playerv2.ServerSelectionMode,
) (player.ConnectTarget, error) {
	if value == "" {
		return nil, errors.New(fieldName + " must not be empty")
	}
	target := player.ServerGroupNameTarget{Name: value, SelectionMode: selectionMode}
	return target, nil
}

func parsePersistentServerTarget(fieldName string, value string, _ playerv2.ServerSelectionMode) (player.ConnectTarget, error) {
	persistentServerID, err := parseUUID(value)
	if err != nil {
		return nil, errors.New(fieldName + " must be a valid UUID")
	}
	target := player.PersistentServerTarget{ID: persistentServerID}
	return target, nil
}

func respondWithConnectResolveError(writer http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, player.ErrServerNotFound):
		respondWithError(writer, http.StatusNotFound, "Server not found")
	case errors.Is(err, player.ErrServerGroupNotFound):
		respondWithError(writer, http.StatusNotFound, "Server group not found")
	case errors.Is(err, player.ErrPersistentServerNotFound):
		respondWithError(writer, http.StatusNotFound, "Persistent server not found")
	case errors.Is(err, player.ErrAmbiguousServerName):
		respondWithError(writer, http.StatusConflict, "Ambiguous server name: a persistent server and a group server share it")
	default:
		respondWithInternalError(writer, err, "Failed to resolve connect target")
	}
}

func buildConnectPlayerResponse(playerID string, outcome player.ConnectOutcome) models.ConnectPlayerResponse {
	result := connectResultOf(outcome)
	response := models.ConnectPlayerResponse{
		Success:  result == models.ConnectResultSuccess,
		Result:   result,
		PlayerID: playerID,
		Message:  connectResultMessages[result],
	}
	if !outcome.NoServerAvailable {
		serverName := outcome.ServerName
		response.ServerName = &serverName
	}
	return response
}
