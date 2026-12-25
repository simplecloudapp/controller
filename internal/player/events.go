package player

import (
	"context"
	"maps"

	"controller-v2/internal/db"
	"controller-v2/internal/logger"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	"go.uber.org/zap"
)

func (s *Service) publishLoginEvent(networkID string, result *LoginResult, connectedProxyName, connectedServerName string) {
	if s.publisher == nil || result == nil {
		return
	}

	s.publisher.PlayerLogin(networkID, result.PlayerID, result.IsNewPlayer, result.NameChanged, &playerv2.PlayerConfig{
		UniqueId:            result.PlayerID,
		Name:                result.Name,
		DisplayName:         result.DisplayName,
		FirstSeen:           result.FirstSeen.UnixMilli(),
		LastSeen:            result.LastSeen.UnixMilli(),
		OnlineTimeSeconds:   result.OnlineTimeSeconds,
		Properties:          result.Properties,
		ConnectedProxyName:  connectedProxyName,
		ConnectedServerName: connectedServerName,
		SessionId:           result.SessionID,
		Connection: &playerv2.PlayerConnectionConfig{
			Online: true,
		},
	})
}

func (s *Service) publishReconciledLoginEvent(networkID string, result *ReconcileOnlinePlayerResult) {
	if s.publisher == nil || result == nil || !result.PublishLogin {
		return
	}

	s.publisher.PlayerLogin(networkID, result.PlayerID, result.IsNewPlayer, result.NameChanged, &playerv2.PlayerConfig{
		UniqueId:            result.PlayerID,
		Name:                result.Name,
		DisplayName:         result.DisplayName,
		FirstSeen:           result.FirstSeen.UnixMilli(),
		LastSeen:            result.LastSeen.UnixMilli(),
		OnlineTimeSeconds:   result.OnlineTimeSeconds,
		Properties:          result.Properties,
		ConnectedProxyName:  result.ConnectedProxyName,
		ConnectedServerName: result.ConnectedServerName,
		SessionId:           result.SessionID,
		Connection: &playerv2.PlayerConnectionConfig{
			Online: true,
		},
	})
}

func (s *Service) publishDisconnectEvent(
	params DisconnectParams,
	result *DisconnectResult,
	playerBeforeDisconnect *WithOnlineStatus,
	updatedPlayer db.NetworkPlayer,
) {
	if s.publisher == nil {
		return
	}

	var proxyName, serverName string
	var config *playerv2.PlayerConfig
	if playerBeforeDisconnect != nil {
		proxyName = derefString(playerBeforeDisconnect.ConnectedProxyName)
		serverName = derefString(playerBeforeDisconnect.ConnectedServerName)
		config = newDisconnectPlayerConfig(*playerBeforeDisconnect, updatedPlayer, result.SessionID)
	}
	s.publisher.PlayerDisconnect(params.NetworkID, params.PlayerID, proxyName, serverName, result.SessionDurationSeconds, config)
}

// Only the pre-disconnect snapshot has the connection details. Its playtime
// and properties can already be stale when the session ends.
func newDisconnectPlayerConfig(player WithOnlineStatus, updatedPlayer db.NetworkPlayer, sessionID string) *playerv2.PlayerConfig {
	if player.Name == "" && player.DisplayName == "" {
		return nil
	}
	player.SessionID = &sessionID
	player.FirstSeen = updatedPlayer.FirstSeen.Time
	player.LastSeen = updatedPlayer.LastSeen.Time
	player.OnlineTimeSeconds = updatedPlayer.OnlineTimeSeconds
	player.Properties = propertiesMapFromJSON(updatedPlayer.Properties)
	return player.EventConfig()
}

func (s *Service) publishProfileChangedEvent(networkID, playerID string, change *profileChange) {
	if s.publisher == nil || change == nil {
		return
	}

	oldProfile := playerProfileToProto(change.previous)
	newProfile := playerProfileToProto(change.current)
	s.publisher.PlayerProfileChanged(networkID, playerID, oldProfile, newProfile)
}

func (s *Service) publishPropertiesUpdatedEvent(ctx context.Context, writtenRow db.NetworkPlayer, oldPropertiesJSON []byte) {
	if s.publisher == nil {
		return
	}

	oldProperties := propertiesMapFromJSON(oldPropertiesJSON)
	properties := propertiesMapFromJSON(writtenRow.Properties)
	if maps.Equal(oldProperties, properties) {
		return
	}

	networkID := writtenRow.NetworkID.String()
	playerID := writtenRow.PlayerID.String()
	var config *playerv2.PlayerConfig
	loadedPlayer, err := s.GetPlayer(ctx, networkID, playerID)
	if err != nil {
		logger.Warn("load player for properties updated event failed",
			zap.String("network_id", networkID),
			zap.String("player_id", playerID),
			zap.Error(err))
	} else {
		config = loadedPlayer.EventConfig()
		// A concurrent write can land between the update and GetPlayer.
		config.Properties = properties
		config.Connection = &playerv2.PlayerConnectionConfig{Online: loadedPlayer.Online}
	}

	s.publisher.PlayerPropertiesUpdated(networkID, playerID, oldProperties, properties, config)
}

// The row stores skinParts as JSON made from the same list, so the event takes
// the list as it is instead of decoding the row's copy.
func (s *Service) publishClientSettingsUpdatedEvent(networkID, playerID string, row db.PlayerClientSetting, skinParts []string) {
	if s.publisher == nil {
		return
	}

	s.publisher.PlayerClientSettingsUpdated(networkID, playerID, &playerv2.PlayerClientSettings{
		Id:                   row.ID.String(),
		SessionId:            row.SessionID.String(),
		ChatMode:             fromStoredChatMode(row.ChatMode),
		Locale:               row.Locale.String,
		MainHand:             fromStoredMainHand(row.MainHand),
		ViewDistance:         row.ViewDistance.Int32,
		ChatColors:           row.ChatColors,
		ClientListingAllowed: row.ClientListingAllowed,
		SkinParts:            skinParts,
		CreatedAt:            row.CreatedAt.Time.UnixMilli(),
		UpdatedAt:            row.UpdatedAt.Time.UnixMilli(),
	})
}

// EventConfig describes the player in an event. It leaves Connection unset,
// because whether the player is still online depends on the event.
func (p *WithOnlineStatus) EventConfig() *playerv2.PlayerConfig {
	return &playerv2.PlayerConfig{
		UniqueId:            p.PlayerID,
		Name:                p.Name,
		DisplayName:         p.DisplayName,
		FirstSeen:           p.FirstSeen.UnixMilli(),
		LastSeen:            p.LastSeen.UnixMilli(),
		OnlineTimeSeconds:   p.OnlineTimeSeconds,
		Properties:          p.Properties,
		ConnectedProxyName:  derefString(p.ConnectedProxyName),
		ConnectedServerName: derefString(p.ConnectedServerName),
		SessionId:           derefString(p.SessionID),
	}
}

func playerProfileToProto(profile db.PlayerProfile) *playerv2.PlayerProfile {
	return &playerv2.PlayerProfile{
		Id:        profile.ID.String(),
		PlayerId:  profile.PlayerID.String(),
		Name:      profile.Name,
		Texture:   profile.Texture.String,
		CreatedAt: profile.CreatedAt.Time.UnixMilli(),
		UpdatedAt: profile.UpdatedAt.Time.UnixMilli(),
	}
}
