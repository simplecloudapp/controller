package events

import (
	"time"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
)

// ServerGroupCreated publishes the creation of a server group.
func (p *EventPublisher) ServerGroupCreated(networkID string, groupID string, config *pb.ServerGroupConfig) {
	if p.natsManager == nil || config == nil {
		return
	}

	event := &pb.ServerGroupCreatedEvent{
		NetworkId:     networkID,
		ServerGroupId: groupID,
		Timestamp:     time.Now().Unix(),
		Config:        config,
	}
	p.publishEventWithRevision(networkID, "group", "created", event)
}

// ServerGroupUpdated publishes a change to a server group.
func (p *EventPublisher) ServerGroupUpdated(networkID string, groupID string, config *pb.ServerGroupConfig) {
	if p.natsManager == nil || config == nil {
		return
	}

	event := &pb.ServerGroupUpdatedEvent{
		NetworkId:     networkID,
		ServerGroupId: groupID,
		Timestamp:     time.Now().Unix(),
		Config:        config,
	}
	p.publishEventWithRevision(networkID, "group", "updated", event)
}

// ServerGroupDeleted publishes the deletion of a server group.
func (p *EventPublisher) ServerGroupDeleted(networkID string, groupID string, name string, config *pb.ServerGroupConfig) {
	if p.natsManager == nil || config == nil {
		return
	}

	event := &pb.ServerGroupDeletedEvent{
		NetworkId:     networkID,
		ServerGroupId: groupID,
		Name:          name,
		Timestamp:     time.Now().Unix(),
		Config:        config,
	}
	p.publishEventWithRevision(networkID, "group", "deleted", event)
}
