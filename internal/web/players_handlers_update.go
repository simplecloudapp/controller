package web

import (
	"controller-v2/internal/models"
	"controller-v2/internal/player"
	"errors"
	"net/http"
)

// handlePatchPlayer godoc
// @Summary Partially update a player
// @Description Partially update admin-managed player fields like online time and optionally reset first/last seen timestamps to now
// @Tags players
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID"
// @Param request body models.PatchPlayerRequest true "Player fields to update"
// @Success 200 {object} models.PlayerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID patch_player
// @Router /v0/players [patch]
func (s *HTTPNetworkScopedRequest) handlePatchPlayer(writer http.ResponseWriter, request *http.Request) {
	playerID, ok := getRequiredValidatedQueryParam(writer, request, "player_id", IsValidUUID, "player_id must be a valid UUID")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	var req models.PatchPlayerRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	result, err := s.playerService.PatchPlayer(request.Context(), s.networkID, playerID, player.PatchPlayerParams{
		OnlineTimeSeconds: req.OnlineTimeSeconds,
		ResetFirstSeen:    req.ResetFirstSeen,
		ResetLastSeen:     req.ResetLastSeen,
	})
	if err != nil {
		switch {
		case errors.Is(err, player.ErrPlayerNotFound):
			respondWithError(writer, http.StatusNotFound, "Player not found")
		case errors.Is(err, player.ErrPlayerPatchNoChanges),
			errors.Is(err, player.ErrPlayerOnlineTimeBounds):
			respondWithError(writer, http.StatusBadRequest, err.Error())
		default:
			respondWithInternalError(writer, err, "Failed to patch player")
		}
		return
	}

	respondWithJSON(writer, http.StatusOK, s.convertPlayerToResponse(*result))
}
