package web

import (
	"controller-v2/internal/models"
	"controller-v2/internal/player"
	"errors"
	"net/http"
)

// handleGetPlayerProperties godoc
// @Summary Get player properties
// @Description Get custom properties for a player
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID"
// @Success 200 {object} models.PlayerPropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID get_player_properties
// @Router /v0/players/properties [get]
func (s *HTTPNetworkScopedRequest) handleGetPlayerProperties(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredQueryParam(writer, request, "player_id")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	properties, err := s.playerService.GetPlayerProperties(request.Context(), s.networkID, playerID)
	if err != nil {
		if errors.Is(err, player.ErrPlayerNotFound) {
			respondWithError(writer, http.StatusNotFound, "Player not found")
			return
		}
		respondWithInternalError(writer, err, "Failed to get player properties")
		return
	}

	response := models.PlayerPropertiesResponse{
		PlayerID:   playerID,
		Properties: properties,
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleUpdatePlayerProperties godoc
// @Summary Update player properties
// @Description Replace all player properties
// @Tags players
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID"
// @Param request body models.UpdatePlayerPropertiesRequest true "Properties"
// @Success 200 {object} models.UpdatePlayerPropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_player_properties
// @Router /v0/players/properties [put]
func (s *HTTPNetworkScopedRequest) handleUpdatePlayerProperties(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredValidatedQueryParam(writer, request, "player_id", IsValidUUID, "player_id must be a valid UUID")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	var req models.UpdatePlayerPropertiesRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if err := s.playerService.UpdatePlayerProperties(request.Context(), s.networkID, playerID, req.Properties); err != nil {
		if errors.Is(err, player.ErrPlayerNotFound) {
			respondWithError(writer, http.StatusNotFound, "Player not found")
			return
		}
		if errors.Is(err, player.ErrPropertiesTooLarge) {
			respondWithError(writer, http.StatusBadRequest, "Properties exceed maximum size (4KB)")
			return
		}
		respondWithInternalError(writer, err, "Failed to update player properties")
		return
	}

	response := models.UpdatePlayerPropertiesResponse{
		PlayerID:   playerID,
		Properties: req.Properties,
		Message:    "Properties updated successfully",
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handlePatchPlayerProperties godoc
// @Summary Patch player properties
// @Description Merge properties with existing ones
// @Tags players
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID"
// @Param request body models.UpdatePlayerPropertiesRequest true "Properties to merge"
// @Success 200 {object} models.UpdatePlayerPropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID patch_player_properties
// @Router /v0/players/properties [patch]
func (s *HTTPNetworkScopedRequest) handlePatchPlayerProperties(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredValidatedQueryParam(writer, request, "player_id", IsValidUUID, "player_id must be a valid UUID")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	var req models.UpdatePlayerPropertiesRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if err := s.playerService.PatchPlayerProperties(request.Context(), s.networkID, playerID, req.Properties); err != nil {
		if errors.Is(err, player.ErrPlayerNotFound) {
			respondWithError(writer, http.StatusNotFound, "Player not found")
			return
		}
		if errors.Is(err, player.ErrPropertiesTooLarge) {
			respondWithError(writer, http.StatusBadRequest, "Properties exceed maximum size (4KB)")
			return
		}
		respondWithInternalError(writer, err, "Failed to patch player properties")
		return
	}

	// Get updated properties
	properties, _ := s.playerService.GetPlayerProperties(request.Context(), s.networkID, playerID)

	response := models.UpdatePlayerPropertiesResponse{
		PlayerID:   playerID,
		Properties: properties,
		Message:    "Properties updated successfully",
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleDeletePlayerProperties godoc
// @Summary Delete player properties
// @Description Delete specific property keys
// @Tags players
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID"
// @Param request body models.DeletePlayerPropertiesRequest true "Keys to delete"
// @Success 200 {object} models.DeletePlayerPropertiesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID delete_player_properties
// @Router /v0/players/properties [delete]
func (s *HTTPNetworkScopedRequest) handleDeletePlayerProperties(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredValidatedQueryParam(writer, request, "player_id", IsValidUUID, "Invalid player_id format")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	var req models.DeletePlayerPropertiesRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	if len(req.Keys) == 0 {
		respondWithError(writer, http.StatusBadRequest, "At least one key is required")
		return
	}

	if err := s.playerService.DeletePlayerProperties(request.Context(), s.networkID, playerID, req.Keys); err != nil {
		if errors.Is(err, player.ErrPlayerNotFound) {
			respondWithError(writer, http.StatusNotFound, "Player not found")
			return
		}
		respondWithInternalError(writer, err, "Failed to delete player properties")
		return
	}

	response := models.DeletePlayerPropertiesResponse{
		PlayerID: playerID,
		Message:  "Properties deleted successfully",
	}

	respondWithJSON(writer, http.StatusOK, response)
}
