package web

import (
	"controller-v2/internal/cache"
	"controller-v2/internal/models"
	"controller-v2/internal/player"
	"controller-v2/internal/wideevent"
	"errors"
	"fmt"
	"net/http"
	"time"

	"go.uber.org/zap"
)

// handleListPlayerProfiles godoc
// @Summary List player profiles
// @Description Get a player's profile history (name/skin changes) on this network. Players who never joined this network have an empty history.
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID (Minecraft UUID)"
// @Param limit query int false "Limit results (default 50)"
// @Param offset query int false "Offset for pagination"
// @Success 200 {object} models.ListPlayerProfilesResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_player_profiles
// @Router /v0/players/profiles [get]
func (s *HTTPNetworkScopedRequest) handleListPlayerProfiles(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredQueryParam(writer, request, "player_id")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	limit, offset, ok := parsePlayerHistoryPagination(writer, request)
	if !ok {
		return
	}

	profiles, total, err := s.playerService.GetPlayerProfiles(request.Context(), s.networkID, playerID, limit, offset)
	if err != nil {
		if event := wideevent.FromContext(request.Context()); event != nil {
			event.SetError("player_service", err.Error())
		}
		respondWithError(writer, http.StatusInternalServerError, "Failed to get player profiles")
		return
	}

	response := models.ListPlayerProfilesResponse{
		Profiles: make([]models.PlayerProfileResponse, 0, len(profiles)),
		Count:    len(profiles),
		Total:    total,
	}

	for _, p := range profiles {
		response.Profiles = append(response.Profiles, models.PlayerProfileResponse{
			ID:        p.ID,
			PlayerID:  p.PlayerID,
			Name:      p.Name,
			Texture:   p.Texture,
			CreatedAt: formatTimestamp(p.CreatedAt),
		})
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		count := len(profiles)
		event.ResultCount = &count
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleGetLatestPlayerProfile godoc
// @Summary Get latest player profile
// @Description Get the most recent profile (name/skin) for a player on this network. Returns 404 for players who never joined this network.
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID (Minecraft UUID)"
// @Success 200 {object} models.PlayerProfileResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID get_latest_player_profile
// @Router /v0/players/profiles/latest [get]
func (s *HTTPNetworkScopedRequest) handleGetLatestPlayerProfile(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredQueryParam(writer, request, "player_id")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	profile, err := s.playerService.GetLatestPlayerProfile(request.Context(), s.networkID, playerID)
	if err != nil {
		if errors.Is(err, player.ErrPlayerNotFound) {
			respondWithError(writer, http.StatusNotFound, "Player or profile not found")
			return
		}
		if event := wideevent.FromContext(request.Context()); event != nil {
			event.SetError("player_service", err.Error())
		}
		respondWithError(writer, http.StatusInternalServerError, "Failed to get player profile")
		return
	}

	response := models.PlayerProfileResponse{
		ID:        profile.ID,
		PlayerID:  profile.PlayerID,
		Name:      profile.Name,
		Texture:   profile.Texture,
		CreatedAt: formatTimestamp(profile.CreatedAt),
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleListPlayerSessions godoc
// @Summary List player sessions
// @Description Get session history for a player on this network
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID (Minecraft UUID)"
// @Param limit query int false "Limit results (default 50)"
// @Param offset query int false "Offset for pagination"
// @Success 200 {object} models.ListPlayerSessionsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_player_sessions
// @Router /v0/players/sessions [get]
func (s *HTTPNetworkScopedRequest) handleListPlayerSessions(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredQueryParam(writer, request, "player_id")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	limit, offset, ok := parsePlayerHistoryPagination(writer, request)
	if !ok {
		return
	}

	sessions, total, err := s.playerService.GetPlayerSessions(request.Context(), s.networkID, playerID, limit, offset)
	if err != nil {
		if errors.Is(err, player.ErrPlayerNotFound) {
			respondWithError(writer, http.StatusNotFound, "Player not found")
			return
		}
		if event := wideevent.FromContext(request.Context()); event != nil {
			event.SetError("player_service", err.Error())
		}
		respondWithError(writer, http.StatusInternalServerError, "Failed to get player sessions")
		return
	}

	response := models.ListPlayerSessionsResponse{
		Sessions: make([]models.PlayerSessionResponse, 0, len(sessions)),
		Count:    len(sessions),
		Total:    total,
	}

	for _, sess := range sessions {
		sessionResp := models.PlayerSessionResponse{
			ID:            sess.ID,
			NetworkID:     sess.NetworkID,
			PlayerID:      sess.PlayerID, // PlayerID IS the Minecraft UUID
			AddressHash:   sess.AddressHash,
			ClientVersion: sess.ClientVersion,
			OnlineMode:    sess.OnlineMode,
			LoginTime:     formatTimestamp(sess.LoginTime),
		}
		if sess.LogoutTime != nil {
			logoutStr := formatTimestamp(*sess.LogoutTime)
			sessionResp.LogoutTime = &logoutStr
			duration := int64(sess.LogoutTime.Sub(sess.LoginTime).Seconds())
			sessionResp.DurationSeconds = &duration
		}
		response.Sessions = append(response.Sessions, sessionResp)
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		count := len(sessions)
		event.ResultCount = &count
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// The counts barely change within minutes, so everyone viewing a network
// shares one result.
const (
	clientVersionsDays           = 30
	clientVersionsCacheTTL       = 10 * time.Minute
	clientVersionsCacheNamespace = "players:client_versions"
)

// handleCountPlayersByClientVersion godoc
// @Summary Count players by client version
// @Description Count the players seen on this network in the last 30 days, by Minecraft client version. Each player counts once, by their latest login. Versions are protocol numbers, which some releases share. The counts can be up to 10 minutes old.
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.PlayerClientVersionsResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID count_players_by_client_version
// @Router /v0/players/client-versions [get]
func (s *HTTPNetworkScopedRequest) handleCountPlayersByClientVersion(writer http.ResponseWriter, request *http.Request) {
	event := wideevent.FromContext(request.Context())
	cacheKey := clientVersionsCacheNamespace + ":" + s.networkID

	if s.responseCache != nil {
		var cached models.PlayerClientVersionsResponse
		if err := s.responseCache.Get(request.Context(), cacheKey, &cached); err == nil {
			if event != nil {
				event.Add(zap.Bool("cache_hit", true))
			}
			writer.Header().Set("X-Cache", "HIT")
			respondWithJSON(writer, http.StatusOK, cached)
			return
		}
	}

	since := time.Now().AddDate(0, 0, -clientVersionsDays)
	counts, err := s.playerService.CountPlayersByClientVersion(request.Context(), s.networkID, since)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to count players by client version")
		return
	}

	response := models.PlayerClientVersionsResponse{
		ClientVersions: make([]models.PlayerClientVersionCount, 0, len(counts)),
	}
	for _, count := range counts {
		response.ClientVersions = append(response.ClientVersions, models.PlayerClientVersionCount{
			ClientVersion: count.ClientVersion,
			PlayerCount:   count.PlayerCount,
		})
	}

	if event != nil {
		count := len(counts)
		event.ResultCount = &count
		event.Add(zap.Bool("cache_hit", false))
	}

	if s.responseCache != nil {
		if cacheErr := s.responseCache.Set(request.Context(), cacheKey, response, clientVersionsCacheTTL); cacheErr != nil && event != nil {
			event.Add(zap.NamedError("cache_error", cacheErr))
		}
	}

	writer.Header().Set("X-Cache", "MISS")
	respondWithJSON(writer, http.StatusOK, response)
}

// handleGetCurrentSession godoc
// @Summary Get current session
// @Description Get the current active session for an online player
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID (Minecraft UUID)"
// @Success 200 {object} models.CurrentSessionResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID get_current_session
// @Router /v0/players/sessions/current [get]
func (s *HTTPNetworkScopedRequest) handleGetCurrentSession(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredQueryParam(writer, request, "player_id")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	session, settings, err := s.playerService.GetCurrentSession(request.Context(), s.networkID, playerID)
	if err != nil {
		if errors.Is(err, player.ErrPlayerNotOnline) {
			respondWithError(writer, http.StatusNotFound, "Player is not online")
			return
		}
		if event := wideevent.FromContext(request.Context()); event != nil {
			event.SetError("player_service", err.Error())
		}
		respondWithError(writer, http.StatusInternalServerError, "Failed to get current session")
		return
	}

	sessionResp := models.PlayerSessionResponse{
		ID:            session.ID,
		NetworkID:     session.NetworkID,
		PlayerID:      session.PlayerID, // PlayerID IS the Minecraft UUID
		AddressHash:   session.AddressHash,
		ClientVersion: session.ClientVersion,
		OnlineMode:    session.OnlineMode,
		LoginTime:     formatTimestamp(session.LoginTime),
	}

	response := models.CurrentSessionResponse{
		Session: sessionResp,
	}

	if settings != nil {
		response.Settings = &models.PlayerClientSettingsResponse{
			ChatMode:             settings.ChatMode,
			Locale:               settings.Locale,
			MainHand:             settings.MainHand,
			ViewDistance:         settings.ViewDistance,
			ChatColors:           settings.ChatColors,
			ClientListingAllowed: settings.ClientListingAllowed,
			SkinParts:            settings.SkinParts,
		}
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleGetClientSettings godoc
// @Summary Get client settings
// @Description Get client settings for an online player's current session
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID (Minecraft UUID)"
// @Success 200 {object} models.PlayerClientSettingsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID get_client_settings
// @Router /v0/players/sessions/settings [get]
func (s *HTTPNetworkScopedRequest) handleGetClientSettings(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredQueryParam(writer, request, "player_id")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	settings, err := s.playerService.GetClientSettings(request.Context(), s.networkID, playerID)
	if err != nil {
		if errors.Is(err, player.ErrPlayerNotOnline) {
			respondWithError(writer, http.StatusNotFound, "Player is not online")
			return
		}
		if event := wideevent.FromContext(request.Context()); event != nil {
			event.SetError("player_service", err.Error())
		}
		respondWithError(writer, http.StatusInternalServerError, "Failed to get client settings")
		return
	}

	response := models.PlayerClientSettingsResponse{
		ChatMode:             settings.ChatMode,
		Locale:               settings.Locale,
		MainHand:             settings.MainHand,
		ViewDistance:         settings.ViewDistance,
		ChatColors:           settings.ChatColors,
		ClientListingAllowed: settings.ClientListingAllowed,
		SkinParts:            settings.SkinParts,
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleUpdateClientSettings godoc
// @Summary Update client settings
// @Description Update client settings for an online player's current session
// @Tags players
// @Accept json
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID (Minecraft UUID)"
// @Param request body models.UpdateClientSettingsRequest true "Settings to update"
// @Success 200 {object} models.UpdateClientSettingsResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID update_client_settings
// @Router /v0/players/sessions/settings [put]
func (s *HTTPNetworkScopedRequest) handleUpdateClientSettings(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredQueryParam(writer, request, "player_id")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	var req models.UpdateClientSettingsRequest
	if !readJSONBody(writer, request, &req) {
		return
	}

	// Get current settings to merge with update
	currentSettings, err := s.playerService.GetClientSettings(request.Context(), s.networkID, playerID)
	if err != nil {
		if errors.Is(err, player.ErrPlayerNotOnline) {
			respondWithError(writer, http.StatusNotFound, "Player is not online")
			return
		}
		if event := wideevent.FromContext(request.Context()); event != nil {
			event.SetError("player_service", err.Error())
		}
		respondWithError(writer, http.StatusInternalServerError, "Failed to get current settings")
		return
	}

	applyClientSettingsUpdate(currentSettings, req)

	// Update settings
	if err := s.playerService.UpdateClientSettings(request.Context(), s.networkID, playerID, *currentSettings); err != nil {
		if errors.Is(err, player.ErrInvalidClientSettings) {
			respondWithError(writer, http.StatusBadRequest, err.Error())
			return
		}
		if event := wideevent.FromContext(request.Context()); event != nil {
			event.SetError("player_service", err.Error())
		}
		respondWithError(writer, http.StatusInternalServerError, "Failed to update client settings")
		return
	}

	response := models.UpdateClientSettingsResponse{
		Success: true,
		Settings: &models.PlayerClientSettingsResponse{
			ChatMode:             currentSettings.ChatMode,
			Locale:               currentSettings.Locale,
			MainHand:             currentSettings.MainHand,
			ViewDistance:         currentSettings.ViewDistance,
			ChatColors:           currentSettings.ChatColors,
			ClientListingAllowed: currentSettings.ClientListingAllowed,
			SkinParts:            currentSettings.SkinParts,
		},
		Message: "Settings updated successfully",
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// applyClientSettingsUpdate sets each setting the request names on settings
// and leaves the others as they are.
func applyClientSettingsUpdate(settings *cache.ClientSettings, req models.UpdateClientSettingsRequest) {
	if req.ChatMode != nil {
		settings.ChatMode = *req.ChatMode
	}
	if req.Locale != nil {
		settings.Locale = *req.Locale
	}
	if req.MainHand != nil {
		settings.MainHand = *req.MainHand
	}
	if req.ViewDistance != nil {
		settings.ViewDistance = *req.ViewDistance
	}
	if req.ChatColors != nil {
		settings.ChatColors = *req.ChatColors
	}
	if req.ClientListingAllowed != nil {
		settings.ClientListingAllowed = *req.ClientListingAllowed
	}
	if req.SkinParts != nil {
		settings.SkinParts = req.SkinParts
	}
}

// handleGetPlayerOnlineTime godoc
// @Summary Get player online time
// @Description Get total online time for a player on this network
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID (Minecraft UUID)"
// @Success 200 {object} models.PlayerOnlineTimeResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID get_player_online_time
// @Router /v0/players/online-time [get]
func (s *HTTPNetworkScopedRequest) handleGetPlayerOnlineTime(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredQueryParam(writer, request, "player_id")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	onlineTime, err := s.playerService.GetPlayerOnlineTime(request.Context(), s.networkID, playerID)
	if err != nil {
		if errors.Is(err, player.ErrPlayerNotFound) {
			respondWithError(writer, http.StatusNotFound, "Player not found")
			return
		}
		if event := wideevent.FromContext(request.Context()); event != nil {
			event.SetError("player_service", err.Error())
		}
		respondWithError(writer, http.StatusInternalServerError, "Failed to get online time")
		return
	}

	// Format time as human-readable string
	hours := onlineTime / 3600
	minutes := (onlineTime % 3600) / 60
	formattedTime := fmt.Sprintf("%dh %dm", hours, minutes)

	response := models.PlayerOnlineTimeResponse{
		PlayerID:          playerID,
		OnlineTimeSeconds: onlineTime,
		FormattedTime:     formattedTime,
	}

	respondWithJSON(writer, http.StatusOK, response)
}
