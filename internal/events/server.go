package events

import (
	"context"
	"errors"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
)

func convertStateStringToProto(state string) pb.ServerState {
	switch state {
	case util.ServerStateQueued, util.ServerStatePreparing:
		return pb.ServerState_SERVER_STATE_PREPARING
	case util.ServerStateStarting:
		return pb.ServerState_SERVER_STATE_STARTING
	case util.ServerStateAvailable:
		return pb.ServerState_SERVER_STATE_AVAILABLE
	case util.ServerStateIngame:
		return pb.ServerState_SERVER_STATE_INGAME
	case util.ServerStateStopping, util.ServerStateCleanup:
		return pb.ServerState_SERVER_STATE_STOPPING
	case util.ServerStateStopped:
		return pb.ServerState_SERVER_STATE_UNSPECIFIED
	default:
		return pb.ServerState_SERVER_STATE_UNSPECIFIED
	}
}

func buildRuntimeInfo(server *db.Server, state pb.ServerState, ip string, port int32, playerCount int32, maxPlayers int32) *pb.ServerRuntimeInfo {
	runtimeInfo := &pb.ServerRuntimeInfo{
		ServerId:    server.ID.String(),
		NumericalId: server.NumericalID,
		State:       state,
		PlayerCount: playerCount,
		MaxPlayers:  maxPlayers,
	}
	if ip != "" {
		runtimeInfo.Ip = ip
	}
	if port > 0 {
		runtimeInfo.Port = port
	}
	if server.ServerhostID.Valid {
		runtimeInfo.ServerhostId = server.ServerhostID.String()
	}
	return runtimeInfo
}

// ServerStarted publishes the start of a server group instance.
func (p *EventPublisher) ServerStarted(networkID string, server *db.Server, groupConfig *pb.ServerGroupConfig) {
	p.publishServerStarted(networkID, server, groupConfig, nil)
}

// ServerStartedWithPersistent publishes the start of a persistent server instance.
func (p *EventPublisher) ServerStartedWithPersistent(networkID string, server *db.Server, psConfig *pb.PersistentServerConfig) {
	p.publishServerStarted(networkID, server, nil, psConfig)
}

func (p *EventPublisher) publishServerStarted(networkID string, server *db.Server, groupConfig *pb.ServerGroupConfig, psConfig *pb.PersistentServerConfig) {
	if p.natsManager == nil {
		return
	}
	if groupConfig == nil && psConfig == nil {
		return
	}

	playerCount, maxPlayers := p.resolveRuntimePlayers(server)
	runtimeInfo := buildRuntimeInfo(server, pb.ServerState_SERVER_STATE_PREPARING, "", 0, playerCount, maxPlayers)

	var baseConfig *pb.BaseServerConfig
	serverGroupID := ""
	persistentServerID := ""
	if groupConfig != nil {
		baseConfig = groupConfig.BaseConfig
		serverGroupID = server.ServerGroupID.String()
	}
	if psConfig != nil {
		baseConfig = psConfig.BaseConfig
		persistentServerID = server.PersistentServerID.String()
	}

	event := &pb.ServerStartedEvent{
		NetworkId:              networkID,
		ServerId:               server.ID.String(),
		ServerGroupId:          serverGroupID,
		Timestamp:              time.Now().Unix(),
		Config:                 baseConfig,
		State:                  pb.ServerState_SERVER_STATE_PREPARING,
		RuntimeInfo:            runtimeInfo,
		GroupConfig:            groupConfig,
		PersistentServerId:     persistentServerID,
		PersistentServerConfig: psConfig,
	}
	p.publishEventWithRevision(networkID, "server", "started", event)
}

// ServerStopped publishes the stop of a server group instance.
func (p *EventPublisher) ServerStopped(networkID string, server *db.Server, groupConfig *pb.ServerGroupConfig, reason string, crashed bool, exitCode int32) {
	p.publishServerStopped(networkID, server, groupConfig, nil, reason, crashed, exitCode)
}

// ServerStoppedWithPersistent publishes the stop of a persistent server instance.
func (p *EventPublisher) ServerStoppedWithPersistent(networkID string, server *db.Server, psConfig *pb.PersistentServerConfig, reason string, crashed bool, exitCode int32) {
	p.publishServerStopped(networkID, server, nil, psConfig, reason, crashed, exitCode)
}

func (p *EventPublisher) publishServerStopped(networkID string, server *db.Server, groupConfig *pb.ServerGroupConfig, psConfig *pb.PersistentServerConfig, reason string, crashed bool, exitCode int32) {
	if p.natsManager == nil {
		return
	}
	if groupConfig == nil && psConfig == nil {
		return
	}

	playerCount, maxPlayers := p.resolveRuntimePlayers(server)
	runtimeInfo := buildRuntimeInfo(server, pb.ServerState_SERVER_STATE_STOPPING, "", 0, playerCount, maxPlayers)
	if server.Ip.Valid {
		runtimeInfo.Ip = server.Ip.String
	}
	if server.Port.Valid {
		runtimeInfo.Port = int32(server.Port.Int64)
	}

	var baseConfig *pb.BaseServerConfig
	serverGroupID := ""
	persistentServerID := ""
	if groupConfig != nil {
		baseConfig = groupConfig.BaseConfig
		serverGroupID = server.ServerGroupID.String()
	}
	if psConfig != nil {
		baseConfig = psConfig.BaseConfig
		persistentServerID = server.PersistentServerID.String()
	}

	event := &pb.ServerStoppedEvent{
		NetworkId:              networkID,
		ServerId:               server.ID.String(),
		ServerGroupId:          serverGroupID,
		Timestamp:              time.Now().Unix(),
		Reason:                 reason,
		Crashed:                crashed,
		ExitCode:               exitCode,
		Config:                 baseConfig,
		RuntimeInfo:            runtimeInfo,
		GroupConfig:            groupConfig,
		PersistentServerId:     persistentServerID,
		PersistentServerConfig: psConfig,
	}
	p.publishEventWithRevision(networkID, "server", "stopped", event)
}

// ServerDeleted publishes the deletion of a server instance.
func (p *EventPublisher) ServerDeleted(networkID string, server *db.Server, groupConfig *pb.ServerGroupConfig, psConfig *pb.PersistentServerConfig) {
	if p.natsManager == nil {
		return
	}

	var baseConfig *pb.BaseServerConfig
	var serverGroupID string
	switch {
	case groupConfig != nil:
		baseConfig = groupConfig.BaseConfig
		serverGroupID = server.ServerGroupID.String()
	case psConfig != nil:
		baseConfig = psConfig.BaseConfig
		serverGroupID = ""
	default:
		return
	}

	playerCount, maxPlayers := p.resolveRuntimePlayers(server)
	runtimeInfo := buildRuntimeInfo(server, pb.ServerState_SERVER_STATE_UNSPECIFIED, "", 0, playerCount, maxPlayers)
	if server.Ip.Valid {
		runtimeInfo.Ip = server.Ip.String
	}
	if server.Port.Valid {
		runtimeInfo.Port = int32(server.Port.Int64)
	}

	persistentServerID := ""
	if psConfig != nil {
		persistentServerID = server.PersistentServerID.String()
	}

	event := &pb.ServerDeletedEvent{
		NetworkId:              networkID,
		ServerId:               server.ID.String(),
		ServerGroupId:          serverGroupID,
		Timestamp:              time.Now().Unix(),
		Config:                 baseConfig,
		RuntimeInfo:            runtimeInfo,
		GroupConfig:            groupConfig,
		PersistentServerId:     persistentServerID,
		PersistentServerConfig: psConfig,
	}
	p.publishEventWithRevision(networkID, "server", "deleted", event)
}

// ServerStateChanged publishes a transition between server runtime states.
func (p *EventPublisher) ServerStateChanged(networkID string, server *db.Server, baseConfig *pb.BaseServerConfig, groupConfig *pb.ServerGroupConfig, psConfig *pb.PersistentServerConfig, oldState, newState pb.ServerState) {
	if p.natsManager == nil || baseConfig == nil {
		return
	}

	playerCount, maxPlayers := p.resolveRuntimePlayers(server)
	runtimeInfo := buildRuntimeInfo(server, newState, "", 0, playerCount, maxPlayers)
	if server.Ip.Valid {
		runtimeInfo.Ip = server.Ip.String
	}
	if server.Port.Valid {
		runtimeInfo.Port = int32(server.Port.Int64)
	}

	serverGroupID := ""
	if server.ServerGroupID.Valid {
		serverGroupID = server.ServerGroupID.String()
	}

	persistentServerID := ""
	if server.PersistentServerID.Valid {
		persistentServerID = server.PersistentServerID.String()
	}

	event := &pb.ServerStateChangedEvent{
		NetworkId:              networkID,
		ServerId:               server.ID.String(),
		ServerGroupId:          serverGroupID,
		Timestamp:              time.Now().Unix(),
		OldState:               oldState,
		NewState:               newState,
		Config:                 baseConfig,
		RuntimeInfo:            runtimeInfo,
		GroupConfig:            groupConfig,
		PersistentServerId:     persistentServerID,
		PersistentServerConfig: psConfig,
	}
	p.publishEventWithRevision(networkID, "server", "state-changed", event)
}

// ServerUpdated publishes a change to a server instance.
func (p *EventPublisher) ServerUpdated(networkID string, server *db.Server, baseConfig *pb.BaseServerConfig, groupConfig *pb.ServerGroupConfig, psConfig *pb.PersistentServerConfig, before *db.Server) {
	if p.natsManager == nil || baseConfig == nil {
		return
	}

	state := convertStateStringToProto(server.State)
	playerCount, maxPlayers := p.resolveRuntimePlayers(server)
	runtimeInfo := buildRuntimeInfo(server, state, "", 0, playerCount, maxPlayers)
	if server.Ip.Valid {
		runtimeInfo.Ip = server.Ip.String
	}
	if server.Port.Valid {
		runtimeInfo.Port = int32(server.Port.Int64)
	}

	serverGroupID := ""
	if server.ServerGroupID.Valid {
		serverGroupID = server.ServerGroupID.String()
	}

	persistentServerID := ""
	if server.PersistentServerID.Valid {
		persistentServerID = server.PersistentServerID.String()
	}

	event := &pb.ServerUpdatedEvent{
		NetworkId:              networkID,
		ServerId:               server.ID.String(),
		ServerGroupId:          serverGroupID,
		Timestamp:              time.Now().Unix(),
		Config:                 baseConfig,
		RuntimeInfo:            runtimeInfo,
		GroupConfig:            groupConfig,
		PersistentServerId:     persistentServerID,
		PersistentServerConfig: psConfig,
	}
	p.publishEventWithRevision(networkID, "server", "updated", event, ServerChangeLogFields(before, server)...)
}

func (p *EventPublisher) resolveRuntimePlayers(server *db.Server) (int32, int32) {
	return p.resolveRuntimePlayersAt(server, time.Now())
}

func (p *EventPublisher) resolveRuntimePlayersAt(server *db.Server, snapshotAt time.Time) (int32, int32) {
	if server == nil {
		return 0, 0
	}

	maxPlayers := int64ToInt32Clamped(server.MaxPlayers)
	if maxPlayers < 0 {
		maxPlayers = 0
	}
	if p == nil || p.metricsStore == nil {
		return 0, maxPlayers
	}

	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	metrics, err := p.metricsStore.GetServerMetrics(ctx, server.ID.String())
	if err != nil {
		if errors.Is(err, cache.ErrKeyNotFound) {
			return 0, maxPlayers
		}
		return 0, maxPlayers
	}
	if !cache.IsMetricsObservationFresh(metrics.UpdatedAt, snapshotAt, cache.DefaultMetricsFreshness) {
		return 0, maxPlayers
	}

	playerCount := int64ToInt32Clamped(metrics.PlayerCount)
	if playerCount < 0 {
		playerCount = 0
	}
	return playerCount, maxPlayers
}
