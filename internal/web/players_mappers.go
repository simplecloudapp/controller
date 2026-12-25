package web

import (
	"controller-v2/internal/models"
	"controller-v2/internal/player"
	"strings"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
)

// Helper function to convert service player to response model
func (s *HTTPNetworkScopedRequest) convertPlayerToResponse(p player.WithOnlineStatus) models.PlayerResponse {
	return models.PlayerResponse{
		ID:                  p.PlayerID, // Minecraft UUID
		Name:                p.Name,
		DisplayName:         p.DisplayName,
		FirstSeen:           formatTimestamp(p.FirstSeen),
		LastSeen:            formatTimestamp(p.LastSeen),
		OnlineTimeSeconds:   p.OnlineTimeSeconds,
		PlaytimeSeconds:     p.OnlineTimeSeconds,
		Properties:          p.Properties,
		Online:              p.Online,
		ConnectedServerName: p.ConnectedServerName,
		ConnectedProxyName:  p.ConnectedProxyName,
		SessionID:           p.SessionID,
	}
}

func (s *HTTPNetworkScopedRequest) convertPlayerToOnlineResponse(p player.WithOnlineStatus) models.OnlinePlayerResponse {
	response := models.OnlinePlayerResponse{
		ID:                  p.PlayerID, // Minecraft UUID
		Name:                p.Name,
		DisplayName:         p.DisplayName,
		OnlineTimeSeconds:   p.OnlineTimeSeconds,
		PlaytimeSeconds:     p.OnlineTimeSeconds,
		Properties:          p.Properties,
		Online:              p.Online,
		ConnectedServerName: p.ConnectedServerName,
		ConnectedProxyName:  p.ConnectedProxyName,
		SessionID:           p.SessionID,
	}

	if !p.FirstSeen.IsZero() {
		response.FirstSeen = formatTimestamp(p.FirstSeen)
	}
	if !p.LastSeen.IsZero() {
		response.LastSeen = formatTimestamp(p.LastSeen)
	}

	return response
}

// connectResultMessages are the response messages of the connect results.
// Older cloud-api versions tell results apart by these texts, so
// NO_SERVER_AVAILABLE keeps "Target server not found", which they map to
// their SERVER_NOT_FOUND.
var connectResultMessages = map[models.ConnectResult]string{
	models.ConnectResultSuccess:           "Player connected successfully",
	models.ConnectResultAlreadyConnected:  "Player is already connected to this server",
	models.ConnectResultNoServerAvailable: "Target server not found",
	models.ConnectResultServerNotFound:    "Target server not found",
	models.ConnectResultFailed:            "Connection failed",
}

// connectResultOf returns the REST result of outcome. A result the proxy left
// unspecified counts as FAILED.
func connectResultOf(outcome player.ConnectOutcome) models.ConnectResult {
	if outcome.NoServerAvailable {
		return models.ConnectResultNoServerAvailable
	}
	switch outcome.Result {
	case playerv2.ConnectResult_CONNECT_RESULT_SUCCESS:
		return models.ConnectResultSuccess
	case playerv2.ConnectResult_CONNECT_RESULT_ALREADY_CONNECTED:
		return models.ConnectResultAlreadyConnected
	case playerv2.ConnectResult_CONNECT_RESULT_SERVER_NOT_FOUND:
		return models.ConnectResultServerNotFound
	default:
		return models.ConnectResultFailed
	}
}

// parseSelectionMode parses a selection mode string, ignoring case, to the
// proto enum. An empty mode is RANDOM; an unknown one is not ok.
func parseSelectionMode(mode string) (playerv2.ServerSelectionMode, bool) {
	switch strings.ToUpper(mode) {
	case "", "RANDOM":
		return playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_RANDOM, true
	case "MIN_PLAYERS":
		return playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MIN_PLAYERS, true
	case "MAX_PLAYERS":
		return playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_MAX_PLAYERS, true
	case "FIRST":
		return playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_FIRST, true
	default:
		return playerv2.ServerSelectionMode_SERVER_SELECTION_MODE_UNSPECIFIED, false
	}
}
