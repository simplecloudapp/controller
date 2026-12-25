// Package events publishes controller resource changes to network event subjects.
package events

import (
	"time"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
)

// BlueprintCreated publishes the creation of a blueprint.
func (p *EventPublisher) BlueprintCreated(networkID string, blueprintID string, config *pb.BlueprintConfig) {
	if p.natsManager == nil || config == nil {
		return
	}

	event := &pb.BlueprintCreatedEvent{
		NetworkId:   networkID,
		BlueprintId: blueprintID,
		Timestamp:   time.Now().Unix(),
		Config:      config,
	}
	_ = PublishEvent(p.natsManager, networkID, "blueprint", "created", event)
}

// BlueprintUpdated publishes a change to a blueprint.
func (p *EventPublisher) BlueprintUpdated(networkID string, blueprintID string, config *pb.BlueprintConfig) {
	if p.natsManager == nil || config == nil {
		return
	}

	event := &pb.BlueprintUpdatedEvent{
		NetworkId:   networkID,
		BlueprintId: blueprintID,
		Timestamp:   time.Now().Unix(),
		Config:      config,
	}
	_ = PublishEvent(p.natsManager, networkID, "blueprint", "updated", event)
}

// BlueprintDeleted publishes the deletion of a blueprint.
func (p *EventPublisher) BlueprintDeleted(networkID string, blueprintID string, name string, config *pb.BlueprintConfig) {
	if p.natsManager == nil || config == nil {
		return
	}

	event := &pb.BlueprintDeletedEvent{
		NetworkId:   networkID,
		BlueprintId: blueprintID,
		Name:        name,
		Timestamp:   time.Now().Unix(),
		Config:      config,
	}
	_ = PublishEvent(p.natsManager, networkID, "blueprint", "deleted", event)
}
