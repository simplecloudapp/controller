package player

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// WithOnlineStatus represents a player with online status information.
type WithOnlineStatus struct {
	PlayerID            string // Minecraft UUID (this IS the player identifier)
	Name                string
	DisplayName         string
	FirstSeen           time.Time
	LastSeen            time.Time
	OnlineTimeSeconds   int64
	Properties          map[string]string
	Online              bool
	ConnectedServerName *string
	ConnectedProxyName  *string
	SessionID           *string
	Texture             string
}

// GetPlayer retrieves a player by Minecraft UUID with online status.
func (s *Service) GetPlayer(ctx context.Context, networkID, playerID string) (*WithOnlineStatus, error) {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return nil, fmt.Errorf("invalid network ID: %w", err)
	}

	var playerUUID pgtype.UUID
	if err := playerUUID.Scan(playerID); err != nil {
		return nil, fmt.Errorf("invalid player UUID: %w", err)
	}

	dbPlayer, err := s.database.Lookup.GetPlayerWithProfile(ctx, db.GetPlayerWithProfileParams{
		NetworkID: networkUUID,
		PlayerID:  playerUUID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPlayerNotFound
		}
		return nil, fmt.Errorf("get player with profile: %w", err)
	}

	result := &WithOnlineStatus{
		PlayerID:          dbPlayer.PlayerID.String(),
		Name:              dbPlayer.CurrentName,
		DisplayName:       dbPlayer.CurrentName,
		FirstSeen:         dbPlayer.FirstSeen.Time,
		LastSeen:          dbPlayer.LastSeen.Time,
		OnlineTimeSeconds: dbPlayer.OnlineTimeSeconds,
		Properties:        propertiesMapFromJSON(dbPlayer.Properties),
		Online:            false,
		Texture:           dbPlayer.CurrentTexture.String,
	}

	onlineData, err := s.playerCache.GetOnlinePlayer(ctx, networkID, playerID)
	if err == nil && onlineData != nil {
		result.Online = true
		*result = withOnlineSession(*result, *onlineData)
	}

	return result, nil
}

// GetPlayerByName retrieves a player by name with online status.
func (s *Service) GetPlayerByName(ctx context.Context, networkID, name string) (*WithOnlineStatus, error) {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return nil, fmt.Errorf("invalid network ID: %w", err)
	}

	dbPlayer, err := s.database.Lookup.GetPlayerByNameOnNetwork(ctx, db.GetPlayerByNameOnNetworkParams{
		NetworkID: networkUUID,
		Lower:     name,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPlayerNotFound
		}
		return nil, fmt.Errorf("get player by name: %w", err)
	}

	return s.GetPlayer(ctx, networkID, dbPlayer.PlayerID.String())
}

// GetOnlinePlayers retrieves all online players for a network.
func (s *Service) GetOnlinePlayers(ctx context.Context, networkID string) ([]WithOnlineStatus, error) {
	onlinePlayers, err := s.playerCache.GetOnlinePlayers(ctx, networkID)
	if err != nil {
		return nil, fmt.Errorf("get online players: %w", err)
	}

	result := make([]WithOnlineStatus, 0, len(onlinePlayers))
	for _, op := range onlinePlayers {
		result = append(result, onlinePlayerDataToStatus(op))
	}

	if err := s.backfillLegacyOnlineProjections(ctx, networkID, result); err != nil {
		return nil, err
	}

	return result, nil
}

// GetOnlinePlayersOnServer retrieves online players connected to a specific server from cache.
func (s *Service) GetOnlinePlayersOnServer(ctx context.Context, networkID, serverName string) ([]WithOnlineStatus, error) {
	onlinePlayers, err := s.playerCache.GetOnlinePlayersOnServer(ctx, networkID, serverName)
	if err != nil {
		return nil, fmt.Errorf("get players on server: %w", err)
	}

	result := make([]WithOnlineStatus, 0, len(onlinePlayers))
	for _, op := range onlinePlayers {
		result = append(result, onlinePlayerDataToStatus(op))
	}

	if err := s.backfillLegacyOnlineProjections(ctx, networkID, result); err != nil {
		return nil, err
	}

	return result, nil
}

// GetOnlinePlayerCount returns the count of online players.
func (s *Service) GetOnlinePlayerCount(ctx context.Context, networkID string) (int64, error) {
	return s.playerCache.GetOnlinePlayerCount(ctx, networkID)
}

// IsPlayerOnline checks if a player is online.
func (s *Service) IsPlayerOnline(ctx context.Context, networkID, playerID string) bool {
	return s.playerCache.IsPlayerOnline(ctx, networkID, playerID)
}

// ListPlayersParams specifies filtering, sorting, and pagination for a player list.
type ListPlayersParams struct {
	NetworkID            string
	Search               string
	Online               *bool
	Server               string
	Proxy                string
	PlayerIDs            []string
	FirstSeenFrom        *time.Time
	FirstSeenTo          *time.Time
	LastSeenFrom         *time.Time
	LastSeenTo           *time.Time
	OnlineTimeSecondsMin *int64
	OnlineTimeSecondsMax *int64
	SortBy               string
	SortOrder            string
	Limit                int32
	Offset               int32
}

const (
	playerPresenceAny     = "any"
	playerPresenceInclude = "include"
	playerPresenceExclude = "exclude"
)

// InvalidListPlayersParamsError reports a caller-supplied ListPlayers
// parameter combination the service rejects; HTTP handlers map it to a
// client error instead of a server fault.
type InvalidListPlayersParamsError struct {
	message string
}

func (e InvalidListPlayersParamsError) Error() string {
	return e.message
}

func invalidListPlayersParams(format string, args ...any) error {
	return InvalidListPlayersParamsError{message: fmt.Sprintf(format, args...)}
}

type playerPresenceFilter struct {
	mode      string
	playerIDs []pgtype.UUID
	onlineSet map[string]bool
}

// NormalizeListPlayersSorting validates sort options and resolves compatibility aliases.
func NormalizeListPlayersSorting(sortBy, sortOrder string) (string, string, error) {
	sortFields := map[string]string{
		"name":                "name",
		"last_seen":           "last_seen",
		"last_login":          "last_seen",
		"online_time_seconds": "online_time_seconds",
		"online_time":         "online_time_seconds",
		"first_seen":          "first_seen",
		"first_login":         "first_seen",
	}

	sortBy = strings.ToLower(strings.TrimSpace(sortBy))
	if sortBy == "" {
		sortBy = "last_seen"
	}
	canonicalSortBy, ok := sortFields[sortBy]
	if !ok {
		return "", "", invalidListPlayersParams("invalid sort_by field; valid options: name, last_seen, last_login, online_time_seconds, online_time, first_seen, first_login")
	}

	sortOrder = strings.ToLower(strings.TrimSpace(sortOrder))
	if sortOrder == "" {
		sortOrder = "desc"
	}
	if sortOrder != "asc" && sortOrder != "desc" {
		return "", "", invalidListPlayersParams("sort_order must be asc or desc")
	}

	return canonicalSortBy, sortOrder, nil
}

// ListPlayers retrieves players with filtering and pagination.
func (s *Service) ListPlayers(ctx context.Context, params ListPlayersParams) ([]WithOnlineStatus, int64, error) {
	listParams, onlineSet, err := s.prepareListPlayersQuery(ctx, params)
	if err != nil {
		return nil, 0, err
	}

	totalCount, err := s.database.Counts.CountNetworkPlayers(ctx, countParamsFromListParams(listParams))
	if err != nil {
		return nil, 0, fmt.Errorf("count players: %w", err)
	}

	players, err := s.database.Lists.ListNetworkPlayers(ctx, listParams)
	if err != nil {
		return nil, 0, fmt.Errorf("list players: %w", err)
	}

	result := make([]WithOnlineStatus, 0, len(players))
	for _, p := range players {
		playerResult := listedPlayerToStatus(p, onlineSet)
		playerResult = s.enrichListedPlayer(ctx, params.NetworkID, playerResult)
		result = append(result, playerResult)
	}

	return result, totalCount, nil
}

func countParamsFromListParams(listParams db.ListNetworkPlayersParams) db.CountNetworkPlayersParams {
	return db.CountNetworkPlayersParams{
		NetworkID:            listParams.NetworkID,
		Search:               listParams.Search,
		PresenceMode:         listParams.PresenceMode,
		PresencePlayerIds:    listParams.PresencePlayerIds,
		FilterPlayerIds:      listParams.FilterPlayerIds,
		FirstSeenFrom:        listParams.FirstSeenFrom,
		FirstSeenTo:          listParams.FirstSeenTo,
		LastSeenFrom:         listParams.LastSeenFrom,
		LastSeenTo:           listParams.LastSeenTo,
		OnlineTimeSecondsMin: listParams.OnlineTimeSecondsMin,
		OnlineTimeSecondsMax: listParams.OnlineTimeSecondsMax,
	}
}

func (s *Service) prepareListPlayersQuery(
	ctx context.Context,
	params ListPlayersParams,
) (db.ListNetworkPlayersParams, map[string]bool, error) {
	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(params.NetworkID); err != nil {
		return db.ListNetworkPlayersParams{}, nil, fmt.Errorf("invalid network ID: %w", err)
	}
	sortBy, sortOrder, err := NormalizeListPlayersSorting(params.SortBy, params.SortOrder)
	if err != nil {
		return db.ListNetworkPlayersParams{}, nil, err
	}
	if err := validateListPlayersRanges(params); err != nil {
		return db.ListNetworkPlayersParams{}, nil, err
	}
	filterPlayerIDs, err := playerUUIDs(params.PlayerIDs)
	if err != nil {
		return db.ListNetworkPlayersParams{}, nil, invalidListPlayersParams("parse player filter IDs: %v", err)
	}
	presence, err := s.preparePlayerPresenceFilter(ctx, params)
	if err != nil {
		return db.ListNetworkPlayersParams{}, nil, err
	}

	limit := params.Limit
	if limit <= 0 {
		limit = 50
	}

	return db.ListNetworkPlayersParams{
		NetworkID:            networkUUID,
		Search:               strings.TrimSpace(params.Search),
		PresenceMode:         presence.mode,
		PresencePlayerIds:    presence.playerIDs,
		FilterPlayerIds:      filterPlayerIDs,
		FirstSeenFrom:        optionalTimestamptz(params.FirstSeenFrom),
		FirstSeenTo:          optionalTimestamptz(params.FirstSeenTo),
		LastSeenFrom:         optionalTimestamptz(params.LastSeenFrom),
		LastSeenTo:           optionalTimestamptz(params.LastSeenTo),
		OnlineTimeSecondsMin: optionalInt8(params.OnlineTimeSecondsMin),
		OnlineTimeSecondsMax: optionalInt8(params.OnlineTimeSecondsMax),
		SortBy:               sortBy,
		SortOrder:            sortOrder,
		PageLimit:            limit,
		PageOffset:           params.Offset,
	}, presence.onlineSet, nil
}

func (s *Service) preparePlayerPresenceFilter(ctx context.Context, params ListPlayersParams) (playerPresenceFilter, error) {
	server := strings.TrimSpace(params.Server)
	proxy := strings.TrimSpace(params.Proxy)
	if err := validatePlayerPresenceFilters(server, proxy, params.Online); err != nil {
		return playerPresenceFilter{}, err
	}

	mode := resolvePlayerPresenceMode(params.Online, server != "" || proxy != "")
	onlineIDs, err := s.listPlayerPresenceIDs(ctx, params.NetworkID, server, proxy)
	if err != nil && mode != playerPresenceAny {
		return playerPresenceFilter{}, err
	}
	// Without a presence filter the online set only decorates the response;
	// a cache outage degrades to everyone shown offline instead of failing
	// the whole list, and the queries never read the ID array, so don't
	// ship it.

	filter := playerPresenceFilter{
		mode:      mode,
		playerIDs: []pgtype.UUID{},
		onlineSet: playerIDSet(onlineIDs),
	}
	if mode == playerPresenceAny {
		return filter, nil
	}
	filter.playerIDs, err = playerUUIDs(onlineIDs)
	if err != nil {
		return playerPresenceFilter{}, fmt.Errorf("parse cached player IDs: %w", err)
	}
	return filter, nil
}

func validatePlayerPresenceFilters(server, proxy string, online *bool) error {
	if online == nil || *online {
		return nil
	}
	if server != "" {
		return invalidListPlayersParams("server filter requires online=true")
	}
	if proxy != "" {
		return invalidListPlayersParams("proxy filter requires online=true")
	}
	return nil
}

func (s *Service) listPlayerPresenceIDs(ctx context.Context, networkID, server, proxy string) ([]string, error) {
	switch {
	case server != "" && proxy != "":
		serverIDs, err := s.playerCache.GetPlayersOnServer(ctx, networkID, server)
		if err != nil {
			return nil, fmt.Errorf("get players on server: %w", err)
		}
		proxyIDs, err := s.playerCache.GetPlayerIDsOnProxy(ctx, networkID, proxy)
		if err != nil {
			return nil, fmt.Errorf("get players on proxy: %w", err)
		}
		return intersectPlayerIDs(serverIDs, proxyIDs), nil
	case server != "":
		playerIDs, err := s.playerCache.GetPlayersOnServer(ctx, networkID, server)
		if err != nil {
			return nil, fmt.Errorf("get players on server: %w", err)
		}
		return playerIDs, nil
	case proxy != "":
		playerIDs, err := s.playerCache.GetPlayerIDsOnProxy(ctx, networkID, proxy)
		if err != nil {
			return nil, fmt.Errorf("get players on proxy: %w", err)
		}
		return playerIDs, nil
	default:
		playerIDs, err := s.playerCache.GetOnlinePlayerIDs(ctx, networkID)
		if err != nil {
			return nil, fmt.Errorf("get online player IDs: %w", err)
		}
		return playerIDs, nil
	}
}

func resolvePlayerPresenceMode(online *bool, connectionFilterSet bool) string {
	if connectionFilterSet || (online != nil && *online) {
		return playerPresenceInclude
	}
	if online != nil {
		return playerPresenceExclude
	}
	return playerPresenceAny
}

func validateListPlayersRanges(params ListPlayersParams) error {
	if params.FirstSeenFrom != nil && params.FirstSeenTo != nil && params.FirstSeenFrom.After(*params.FirstSeenTo) {
		return invalidListPlayersParams("first_seen_from must be before or equal to first_seen_to")
	}
	if params.LastSeenFrom != nil && params.LastSeenTo != nil && params.LastSeenFrom.After(*params.LastSeenTo) {
		return invalidListPlayersParams("last_seen_from must be before or equal to last_seen_to")
	}
	if params.OnlineTimeSecondsMin != nil && *params.OnlineTimeSecondsMin < 0 {
		return invalidListPlayersParams("online_time_seconds_min must be non-negative")
	}
	if params.OnlineTimeSecondsMax != nil && *params.OnlineTimeSecondsMax < 0 {
		return invalidListPlayersParams("online_time_seconds_max must be non-negative")
	}
	if params.OnlineTimeSecondsMin != nil && params.OnlineTimeSecondsMax != nil &&
		*params.OnlineTimeSecondsMin > *params.OnlineTimeSecondsMax {
		return invalidListPlayersParams("online_time_seconds_min must be less than or equal to online_time_seconds_max")
	}
	return nil
}

func optionalTimestamptz(value *time.Time) pgtype.Timestamptz {
	if value == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *value, Valid: true}
}

func optionalInt8(value *int64) pgtype.Int8 {
	if value == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *value, Valid: true}
}

func intersectPlayerIDs(left, right []string) []string {
	rightSet := playerIDSet(right)
	result := make([]string, 0, len(left))
	for _, playerID := range left {
		if rightSet[playerID] {
			result = append(result, playerID)
		}
	}
	return result
}

func playerUUIDs(playerIDs []string) ([]pgtype.UUID, error) {
	result := make([]pgtype.UUID, 0, len(playerIDs))
	for _, playerID := range playerIDs {
		var id pgtype.UUID
		if err := id.Scan(playerID); err != nil {
			return nil, fmt.Errorf("invalid player UUID %q: %w", playerID, err)
		}
		result = append(result, id)
	}
	return result, nil
}

func playerIDSet(playerIDs []string) map[string]bool {
	set := make(map[string]bool, len(playerIDs))
	for _, playerID := range playerIDs {
		set[playerID] = true
	}
	return set
}

func listedPlayerToStatus(player db.ListNetworkPlayersRow, onlineSet map[string]bool) WithOnlineStatus {
	playerID := player.PlayerID.String()
	return WithOnlineStatus{
		PlayerID:          playerID,
		Name:              player.CurrentName,
		DisplayName:       player.CurrentName,
		FirstSeen:         player.FirstSeen.Time,
		LastSeen:          player.LastSeen.Time,
		OnlineTimeSeconds: player.OnlineTimeSeconds,
		Properties:        propertiesMapFromJSON(player.Properties),
		Online:            onlineSet[playerID],
	}
}

func (s *Service) enrichListedPlayer(ctx context.Context, networkID string, player WithOnlineStatus) WithOnlineStatus {
	if !player.Online {
		return player
	}
	onlineData, err := s.playerCache.GetOnlinePlayer(ctx, networkID, player.PlayerID)
	if err != nil {
		return player
	}
	return withOnlineSession(player, *onlineData)
}

func withOnlineSession(player WithOnlineStatus, onlineData cache.OnlinePlayerData) WithOnlineStatus {
	if onlineData.ConnectedServerName != "" {
		player.ConnectedServerName = &onlineData.ConnectedServerName
	}
	if onlineData.ConnectedProxyName != "" {
		player.ConnectedProxyName = &onlineData.ConnectedProxyName
	}
	if onlineData.SessionID != "" {
		player.SessionID = &onlineData.SessionID
	}
	if onlineData.DisplayName != "" {
		player.DisplayName = onlineData.DisplayName
	}
	return player
}
