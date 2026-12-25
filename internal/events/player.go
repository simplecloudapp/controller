package events

import (
	"time"

	adventurev1 "buf.build/gen/go/simplecloud/adventure/protocolbuffers/go"
	pb "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
)

// PlayerLogin publishes a player login event for the session and proxy in config.
func (p *EventPublisher) PlayerLogin(networkID, playerID string, isNewPlayer, nameChanged bool, config *pb.PlayerConfig) {
	if p.natsManager == nil {
		return
	}

	event := &pb.PlayerLoginEvent{
		NetworkId:   networkID,
		PlayerId:    playerID,
		ProxyName:   config.GetConnectedProxyName(),
		Timestamp:   time.Now().UnixMilli(),
		Config:      config,
		SessionId:   config.GetSessionId(),
		IsNewPlayer: isNewPlayer,
		NameChanged: nameChanged,
	}
	_ = PublishEvent(p.natsManager, networkID, "player", "login", event)
}

// PlayerDisconnect publishes a player disconnect event
func (p *EventPublisher) PlayerDisconnect(networkID, playerID, proxyName, serverName string, sessionDurationSeconds int64, config *pb.PlayerConfig) {
	if p.natsManager == nil {
		return
	}

	event := &pb.PlayerDisconnectEvent{
		NetworkId:              networkID,
		PlayerId:               playerID,
		ProxyName:              proxyName,
		ServerName:             serverName,
		Timestamp:              time.Now().UnixMilli(),
		Config:                 config,
		SessionDurationSeconds: sessionDurationSeconds,
	}
	_ = PublishEvent(p.natsManager, networkID, "player", "disconnect", event)
}

// PlayerServerSwitch publishes a player server switch event
func (p *EventPublisher) PlayerServerSwitch(networkID, playerID, previousServerName, newServerName string, config *pb.PlayerConfig) {
	if p.natsManager == nil {
		return
	}

	event := &pb.PlayerServerSwitchEvent{
		NetworkId:          networkID,
		PlayerId:           playerID,
		PreviousServerName: previousServerName,
		NewServerName:      newServerName,
		Timestamp:          time.Now().UnixMilli(),
		Config:             config,
	}
	_ = PublishEvent(p.natsManager, networkID, "player", "server-switch", event)
}

// PlayerKick publishes a player kick event for the server in config. A nil
// config publishes the event without a player or server.
func (p *EventPublisher) PlayerKick(networkID, playerID string, reason *adventurev1.AdventureComponent, config *pb.PlayerConfig) {
	if p.natsManager == nil {
		return
	}

	event := &pb.PlayerKickEvent{
		NetworkId:  networkID,
		PlayerId:   playerID,
		ServerName: config.GetConnectedServerName(),
		KickReason: reason,
		Timestamp:  time.Now().UnixMilli(),
		Config:     config,
	}
	_ = PublishEvent(p.natsManager, networkID, "player", "kick", event)
}

// PlayerProfileChanged publishes a player profile changed event
func (p *EventPublisher) PlayerProfileChanged(networkID, playerID string, oldProfile, newProfile *pb.PlayerProfile) {
	if p.natsManager == nil {
		return
	}

	event := &pb.PlayerProfileChangedEvent{
		NetworkId:  networkID,
		PlayerId:   playerID,
		Timestamp:  time.Now().UnixMilli(),
		OldProfile: oldProfile,
		NewProfile: newProfile,
	}
	_ = PublishEvent(p.natsManager, networkID, "player", "profile-changed", event)
}

// PlayerPropertiesUpdated publishes the properties that one write replaced and
// the properties it wrote. config is nil when the player could not be loaded
// after the write.
func (p *EventPublisher) PlayerPropertiesUpdated(networkID, playerID string, oldProperties, properties map[string]string, config *pb.PlayerConfig) {
	if p.natsManager == nil {
		return
	}

	event := &pb.PlayerPropertiesUpdatedEvent{
		NetworkId:     networkID,
		PlayerId:      playerID,
		Timestamp:     time.Now().UnixMilli(),
		Properties:    properties,
		OldProperties: oldProperties,
		Config:        config,
	}
	_ = PublishEvent(p.natsManager, networkID, "player", "properties-updated", event)
}

// PlayerClientSettingsUpdated publishes a player client settings updated event
// for the session in settings.
func (p *EventPublisher) PlayerClientSettingsUpdated(networkID, playerID string, settings *pb.PlayerClientSettings) {
	if p.natsManager == nil {
		return
	}

	event := &pb.PlayerClientSettingsUpdatedEvent{
		NetworkId: networkID,
		PlayerId:  playerID,
		SessionId: settings.GetSessionId(),
		Timestamp: time.Now().UnixMilli(),
		Settings:  settings,
	}
	_ = PublishEvent(p.natsManager, networkID, "player", "client-settings-updated", event)
}
