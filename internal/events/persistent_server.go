package events

import (
	"controller-v2/internal/db"
	"time"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
)

// PersistentServerStarted publishes the start of a persistent server instance.
func (p *EventPublisher) PersistentServerStarted(networkID string, server *db.Server, psConfig *pb.PersistentServerConfig) {
	if p.natsManager == nil || psConfig == nil {
		return
	}

	playerCount, maxPlayers := p.resolveRuntimePlayers(server)
	runtimeInfo := buildRuntimeInfo(server, pb.ServerState_SERVER_STATE_PREPARING, "", 0, playerCount, maxPlayers)

	event := &pb.PersistentServerStartedEvent{
		NetworkId:          networkID,
		PersistentServerId: server.PersistentServerID.String(),
		ServerId:           server.ID.String(),
		Timestamp:          time.Now().Unix(),
		Config:             psConfig,
		RuntimeInfo:        runtimeInfo,
	}
	p.publishEventWithRevision(networkID, "persistent-server", "started", event)
}

// PersistentServerStopped publishes the stop of a persistent server instance.
func (p *EventPublisher) PersistentServerStopped(networkID string, server *db.Server, psConfig *pb.PersistentServerConfig, reason string, crashed bool, exitCode int32) {
	if p.natsManager == nil || psConfig == nil {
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

	event := &pb.PersistentServerStoppedEvent{
		NetworkId:          networkID,
		PersistentServerId: server.PersistentServerID.String(),
		ServerId:           server.ID.String(),
		Timestamp:          time.Now().Unix(),
		Reason:             reason,
		Crashed:            crashed,
		ExitCode:           exitCode,
		Config:             psConfig,
		RuntimeInfo:        runtimeInfo,
	}
	p.publishEventWithRevision(networkID, "persistent-server", "stopped", event)
}

// PersistentServerCreated publishes the creation of a persistent server definition.
func (p *EventPublisher) PersistentServerCreated(networkID string, persistentServer *db.PersistentServer, config *pb.PersistentServerConfig) {
	if p.natsManager == nil || persistentServer == nil {
		return
	}

	event := &pb.PersistentServerCreatedEvent{
		NetworkId:          networkID,
		PersistentServerId: persistentServer.ID.String(),
		Timestamp:          time.Now().Unix(),
		Config:             config,
	}
	p.publishEventWithRevision(networkID, "persistent-server", "created", event)
}

// PersistentServerUpdated publishes a change to a persistent server definition.
func (p *EventPublisher) PersistentServerUpdated(networkID string, persistentServer *db.PersistentServer, config *pb.PersistentServerConfig) {
	if p.natsManager == nil || persistentServer == nil {
		return
	}

	event := &pb.PersistentServerUpdatedEvent{
		NetworkId:          networkID,
		PersistentServerId: persistentServer.ID.String(),
		Timestamp:          time.Now().Unix(),
		Config:             config,
	}
	p.publishEventWithRevision(networkID, "persistent-server", "updated", event)
}

// PersistentServerDeleted publishes the deletion of a persistent server definition.
func (p *EventPublisher) PersistentServerDeleted(networkID string, persistentServer *db.PersistentServer, name string, config *pb.PersistentServerConfig) {
	if p.natsManager == nil || persistentServer == nil {
		return
	}

	event := &pb.PersistentServerDeletedEvent{
		NetworkId:          networkID,
		PersistentServerId: persistentServer.ID.String(),
		Name:               name,
		Timestamp:          time.Now().Unix(),
		Config:             config,
	}
	p.publishEventWithRevision(networkID, "persistent-server", "deleted", event)
}
