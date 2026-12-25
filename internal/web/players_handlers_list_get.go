package web

import (
	"controller-v2/internal/models"
	"controller-v2/internal/player"
	"controller-v2/internal/wideevent"
	"errors"
	"net/http"
)

// handleListPlayers godoc
// @Summary List players
// @Description Get a list of players for a network with optional filtering
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param online query bool false "Filter by online status"
// @Param server query string false "Filter by exact connected server name; implies online=true"
// @Param proxy query string false "Filter by exact connected proxy name; implies online=true"
// @Param player_id query []string false "Filter by player UUID; repeat the parameter or use comma-separated values"
// @Param first_seen_from query string false "Include players first seen at or after this RFC3339 timestamp" format(date-time)
// @Param first_seen_to query string false "Include players first seen at or before this RFC3339 timestamp" format(date-time)
// @Param last_seen_from query string false "Include players last seen at or after this RFC3339 timestamp" format(date-time)
// @Param last_seen_to query string false "Include players last seen at or before this RFC3339 timestamp" format(date-time)
// @Param online_time_seconds_min query integer false "Minimum accumulated online time in seconds" minimum(0)
// @Param online_time_seconds_max query integer false "Maximum accumulated online time in seconds" minimum(0)
// @Param search query string false "Case-insensitive literal substring search against the current name"
// @Param sort_by query string false "Sort field" Enums(name,last_seen,last_login,online_time_seconds,online_time,first_seen,first_login) default(last_seen)
// @Param sort_order query string false "Sort order" Enums(asc,desc) default(desc)
// @Param limit query int false "Limit results (default 50, maximum 1000)"
// @Param offset query int false "Offset for pagination" default(0)
// @Success 200 {object} models.ListPlayersResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_players
// @Router /v0/players [get]
func (s *HTTPNetworkScopedRequest) handleListPlayers(writer http.ResponseWriter, request *http.Request) {
	params, err := parsePlayerListFilters(request)
	if err != nil {
		respondWithError(writer, http.StatusBadRequest, err.Error())
		return
	}
	params.NetworkID = s.networkID

	players, total, err := s.playerService.ListPlayers(request.Context(), params)
	if err != nil {
		var invalidParams player.InvalidListPlayersParamsError
		if errors.As(err, &invalidParams) {
			respondWithError(writer, http.StatusBadRequest, invalidParams.Error())
			return
		}
		respondWithInternalError(writer, err, "Failed to list players")
		return
	}

	response := models.ListPlayersResponse{
		Players: make([]models.PlayerResponse, 0, len(players)),
		Count:   len(players),
		Total:   total,
	}

	for _, p := range players {
		response.Players = append(response.Players, s.convertPlayerToResponse(p))
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		count := len(players)
		event.ResultCount = &count
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleGetPlayer godoc
// @Summary Get player by UUID
// @Description Get a player by their Minecraft UUID
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param player_id query string true "Player UUID"
// @Success 200 {object} models.PlayerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID get_player
// @Router /v0/players/id [get]
func (s *HTTPNetworkScopedRequest) handleGetPlayer(writer http.ResponseWriter, request *http.Request) {

	playerID, ok := getRequiredValidatedQueryParam(writer, request, "player_id", IsValidUUID, "player_id must be a valid UUID")
	if !ok {
		return
	}

	s.setWideEventPlayerID(request, playerID)

	p, err := s.playerService.GetPlayer(request.Context(), s.networkID, playerID)
	if err != nil {
		if errors.Is(err, player.ErrPlayerNotFound) {
			respondWithError(writer, http.StatusNotFound, "Player not found")
			return
		}
		respondWithInternalError(writer, err, "Failed to get player")
		return
	}

	response := s.convertPlayerToResponse(*p)
	respondWithJSON(writer, http.StatusOK, response)
}

// handleGetPlayerByName godoc
// @Summary Get player by name
// @Description Get a player by their name
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param name query string true "Player name"
// @Success 200 {object} models.PlayerResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 404 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID get_player_by_name
// @Router /v0/players/name [get]
func (s *HTTPNetworkScopedRequest) handleGetPlayerByName(writer http.ResponseWriter, request *http.Request) {

	name := request.URL.Query().Get("name")
	if name == "" {
		respondWithError(writer, http.StatusBadRequest, "name is required")
		return
	}
	if !IsValidPlayerName(name) {
		respondWithError(writer, http.StatusBadRequest, "name exceeds maximum length (16 characters)")
		return
	}

	p, err := s.playerService.GetPlayerByName(request.Context(), s.networkID, name)
	if err != nil {
		if errors.Is(err, player.ErrPlayerNotFound) {
			respondWithError(writer, http.StatusNotFound, "Player not found")
			return
		}
		respondWithInternalError(writer, err, "Failed to get player")
		return
	}

	response := s.convertPlayerToResponse(*p)
	respondWithJSON(writer, http.StatusOK, response)
}

// handleListOnlinePlayers godoc
// @Summary List online players
// @Description Get a list of online players
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param server query string false "Filter by connected server"
// @Success 200 {object} models.OnlinePlayersResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID list_online_players
// @Router /v0/players/online [get]
func (s *HTTPNetworkScopedRequest) handleListOnlinePlayers(writer http.ResponseWriter, request *http.Request) {

	serverFilter := request.URL.Query().Get("server")

	var players []player.WithOnlineStatus
	if serverFilter != "" {
		fetchedPlayers, err := s.playerService.GetOnlinePlayersOnServer(request.Context(), s.networkID, serverFilter)
		if err != nil {
			respondWithInternalError(writer, err, "Failed to get players on server")
			return
		}
		players = fetchedPlayers
	} else {
		fetchedPlayers, err := s.playerService.GetOnlinePlayers(request.Context(), s.networkID)
		if err != nil {
			respondWithInternalError(writer, err, "Failed to get online players")
			return
		}
		players = fetchedPlayers
	}

	response := models.OnlinePlayersResponse{
		Players: make([]models.OnlinePlayerResponse, 0, len(players)),
		Count:   len(players),
	}

	for _, p := range players {
		response.Players = append(response.Players, s.convertPlayerToOnlineResponse(p))
	}

	if event := wideevent.FromContext(request.Context()); event != nil {
		count := len(players)
		event.ResultCount = &count
	}

	respondWithJSON(writer, http.StatusOK, response)
}

// handleGetOnlinePlayerCount godoc
// @Summary Get online player count
// @Description Get the count of online players
// @Tags players
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.OnlinePlayerCountResponse
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID get_online_player_count
// @Router /v0/players/online/count [get]
func (s *HTTPNetworkScopedRequest) handleGetOnlinePlayerCount(writer http.ResponseWriter, request *http.Request) {

	count, err := s.playerService.GetOnlinePlayerCount(request.Context(), s.networkID)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to get online player count")
		return
	}

	response := models.OnlinePlayerCountResponse{
		Count: count,
	}

	respondWithJSON(writer, http.StatusOK, response)
}
