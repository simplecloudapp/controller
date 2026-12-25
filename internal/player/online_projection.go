package player

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/logger"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

// legacyOnlineHealTimeout bounds a background heal pass; healing tens of
// thousands of legacy entries takes well under a minute, so hitting this
// means the cache is unhealthy and the next online read should retry instead.
const legacyOnlineHealTimeout = 5 * time.Minute

func onlinePlayerDataToStatus(data cache.OnlinePlayerData) WithOnlineStatus {
	properties := cloneStringMap(data.Properties)
	if properties == nil {
		properties = map[string]string{}
	}

	result := WithOnlineStatus{
		PlayerID:          data.PlayerID,
		Name:              data.Name,
		DisplayName:       data.DisplayName,
		FirstSeen:         data.FirstSeen,
		LastSeen:          data.LastSeen,
		OnlineTimeSeconds: data.OnlineTimeSeconds,
		Properties:        properties,
		Online:            true,
	}
	if result.DisplayName == "" {
		result.DisplayName = result.Name
	}
	if data.ConnectedServerName != "" {
		result.ConnectedServerName = &data.ConnectedServerName
	}
	if data.ConnectedProxyName != "" {
		result.ConnectedProxyName = &data.ConnectedProxyName
	}
	if data.SessionID != "" {
		result.SessionID = &data.SessionID
	}
	return result
}

func applyPreparedProjection(reconciledPresence *cache.OnlinePlayerData, prepared *preparedLogin) {
	reconciledPresence.FirstSeen = prepared.firstSeen
	reconciledPresence.LastSeen = prepared.lastSeen
	reconciledPresence.OnlineTimeSeconds = prepared.onlineTimeSeconds
	reconciledPresence.Properties = cloneStringMap(prepared.properties)
}

// ensureOnlineProjection carries projection fields over from the existing
// cache entry and falls back to the database when the entry predates the
// projection fields (written by a pre-projection controller version, marked
// by a zero FirstSeen).
func (s *Service) ensureOnlineProjection(ctx context.Context, networkID string, reconciledPresence *cache.OnlinePlayerData, cachedPresence *cache.OnlinePlayerData) error {
	preserveOnlineProjection(reconciledPresence, cachedPresence)
	if !reconciledPresence.FirstSeen.IsZero() {
		return nil
	}
	return s.loadOnlineProjection(ctx, networkID, reconciledPresence)
}

// backfillLegacyOnlineProjections fills projection fields for cache entries
// written by a pre-projection controller version, so online responses stay
// correct across the rolling deploy. The fetched projections are also written
// back to the cache in the background, so each legacy entry costs at most a
// few DB reads before the cache serves it directly.
func (s *Service) backfillLegacyOnlineProjections(ctx context.Context, networkID string, players []WithOnlineStatus) error {
	legacyPlayerIndexByID := make(map[string]int)
	legacyPlayerUUIDs := make([]pgtype.UUID, 0)
	for i, p := range players {
		if !p.FirstSeen.IsZero() {
			continue
		}
		var legacyPlayerUUID pgtype.UUID
		if err := legacyPlayerUUID.Scan(p.PlayerID); err != nil {
			continue
		}
		legacyPlayerIndexByID[p.PlayerID] = i
		legacyPlayerUUIDs = append(legacyPlayerUUIDs, legacyPlayerUUID)
	}
	if len(legacyPlayerUUIDs) == 0 {
		return nil
	}

	var networkUUID pgtype.UUID
	if err := networkUUID.Scan(networkID); err != nil {
		return fmt.Errorf("invalid network ID: %w", err)
	}

	dbPlayers, err := s.database.Lookup.ListNetworkPlayersByIDs(ctx, db.ListNetworkPlayersByIDsParams{
		NetworkID: networkUUID,
		PlayerIds: legacyPlayerUUIDs,
	})
	if err != nil {
		return fmt.Errorf("backfill legacy online players: %w", err)
	}

	healed := make([]WithOnlineStatus, 0, len(dbPlayers))
	for _, p := range dbPlayers {
		i, ok := legacyPlayerIndexByID[p.PlayerID.String()]
		if !ok {
			continue
		}
		players[i].FirstSeen = p.FirstSeen.Time
		players[i].LastSeen = p.LastSeen.Time
		players[i].OnlineTimeSeconds = p.OnlineTimeSeconds
		players[i].Properties = propertiesMapFromJSON(p.Properties)
		healed = append(healed, players[i])
	}

	s.scheduleLegacyProjectionHeal(networkID, healed)
	return nil
}

// scheduleLegacyProjectionHeal writes backfilled projections to the cache in
// the background so legacy entries stop requiring DB reads. Single-flight:
// concurrent online reads during the post-deploy window would otherwise queue
// up identical heal work.
func (s *Service) scheduleLegacyProjectionHeal(networkID string, statuses []WithOnlineStatus) {
	if len(statuses) == 0 || !s.legacyHealInFlight.CompareAndSwap(false, true) {
		return
	}

	go func() {
		defer s.legacyHealInFlight.Store(false)

		ctx, cancel := context.WithTimeout(context.Background(), legacyOnlineHealTimeout)
		defer cancel()

		for _, status := range statuses {
			if err := s.healLegacyOnlineProjection(ctx, networkID, status); err != nil {
				// Likely a cache outage; the next online read retriggers the heal.
				logger.Warn("heal legacy online projection failed",
					zap.String("network_id", networkID),
					zap.String("player_id", status.PlayerID),
					zap.Error(err))
				return
			}
		}
	}()
}

// healLegacyOnlineProjection fills only missing projection fields, so it never
// overwrites concurrent server switches, relogins, or disconnects with the
// snapshot it was scheduled with.
func (s *Service) healLegacyOnlineProjection(ctx context.Context, networkID string, status WithOnlineStatus) error {
	return s.playerCache.SetOnlinePlayerProjectionIfMissing(ctx, networkID, status.PlayerID, cache.OnlinePlayerProjection{
		FirstSeen:         status.FirstSeen,
		LastSeen:          status.LastSeen,
		OnlineTimeSeconds: status.OnlineTimeSeconds,
		Properties:        status.Properties,
	})
}

func preserveOnlineProjection(reconciledPresence *cache.OnlinePlayerData, cachedPresence *cache.OnlinePlayerData) {
	if cachedPresence == nil {
		return
	}
	if reconciledPresence.FirstSeen.IsZero() {
		reconciledPresence.FirstSeen = cachedPresence.FirstSeen
	}
	if reconciledPresence.LastSeen.IsZero() {
		reconciledPresence.LastSeen = cachedPresence.LastSeen
	}
	if reconciledPresence.OnlineTimeSeconds == 0 {
		reconciledPresence.OnlineTimeSeconds = cachedPresence.OnlineTimeSeconds
	}
	if reconciledPresence.Properties == nil {
		reconciledPresence.Properties = cloneStringMap(cachedPresence.Properties)
	}
}

func (s *Service) loadOnlineProjection(ctx context.Context, networkID string, reconciledPresence *cache.OnlinePlayerData) error {
	networkUUID, playerUUID, err := parseNetworkAndPlayerUUIDs(networkID, reconciledPresence.PlayerID)
	if err != nil {
		return err
	}

	dbPlayer, err := s.database.Lookup.GetPlayerWithProfile(ctx, db.GetPlayerWithProfileParams{
		NetworkID: networkUUID,
		PlayerID:  playerUUID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPlayerNotFound
		}
		return fmt.Errorf("load online projection: %w", err)
	}

	if reconciledPresence.Name == "" {
		reconciledPresence.Name = dbPlayer.CurrentName
	}
	if reconciledPresence.DisplayName == "" {
		reconciledPresence.DisplayName = reconciledPresence.Name
	}
	reconciledPresence.FirstSeen = dbPlayer.FirstSeen.Time
	reconciledPresence.LastSeen = dbPlayer.LastSeen.Time
	reconciledPresence.OnlineTimeSeconds = dbPlayer.OnlineTimeSeconds
	reconciledPresence.Properties = propertiesMapFromJSON(dbPlayer.Properties)
	return nil
}

func (s *Service) syncCachedOnlinePlayerFromStatus(ctx context.Context, networkID string, status WithOnlineStatus) {
	if err := s.playerCache.UpdateOnlinePlayerProjection(ctx, networkID, status.PlayerID, cache.OnlinePlayerProjection{
		FirstSeen:         status.FirstSeen,
		LastSeen:          status.LastSeen,
		OnlineTimeSeconds: status.OnlineTimeSeconds,
		Properties:        status.Properties,
	}); err != nil {
		logger.Warn("sync online player projection cache failed",
			zap.String("network_id", networkID),
			zap.String("player_id", status.PlayerID),
			zap.Error(err))
	}
}

func (s *Service) syncCachedOnlinePlayerFromNetworkPlayer(ctx context.Context, player db.NetworkPlayer) {
	networkID := player.NetworkID.String()
	playerID := player.PlayerID.String()
	if err := s.playerCache.UpdateOnlinePlayerProjection(ctx, networkID, playerID, cache.OnlinePlayerProjection{
		FirstSeen:         player.FirstSeen.Time,
		LastSeen:          player.LastSeen.Time,
		OnlineTimeSeconds: player.OnlineTimeSeconds,
		Properties:        propertiesMapFromJSON(player.Properties),
	}); err != nil {
		logger.Warn("sync online player projection cache failed",
			zap.String("network_id", networkID),
			zap.String("player_id", playerID),
			zap.Error(err))
	}
}

func propertiesMapFromJSON(data []byte) map[string]string {
	properties := make(map[string]string)
	if len(data) > 0 {
		_ = json.Unmarshal(data, &properties)
	}
	return properties
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
