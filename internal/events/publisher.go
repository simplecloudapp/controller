package events

import (
	"controller-v2/internal/nats"
	"controller-v2/internal/wideevent"
	"fmt"

	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// PublishEvent marshals an event and publishes it to its network resource subject.
func PublishEvent(natsManager *nats.ConnectionManager, networkID, resource, action string, event proto.Message, logFields ...zap.Field) error {
	return PublishEventWithHeader(natsManager, networkID, resource, action, nil, event, logFields...)
}

// PublishEventWithHeader is PublishEvent with header on the message.
func PublishEventWithHeader(natsManager *nats.ConnectionManager, networkID, resource, action string, header natsgo.Header, event proto.Message, logFields ...zap.Field) error {
	channel := fmt.Sprintf("%s.event.%s.%s", networkID, resource, action)

	wideEvent := wideevent.New("event_publish")
	wideEvent.Operation = "publish_event"
	wideEvent.NetworkID = networkID
	wideEvent.Subject = channel
	wideEvent.Add(zap.String("resource", resource), zap.String("action", action))
	addEventContext(wideEvent, event)
	wideEvent.Add(logFields...)
	defer wideevent.Emit(wideEvent)

	bytes, err := proto.Marshal(event)
	if err != nil {
		wideEvent.SetError("marshal_failed", err.Error())
		return fmt.Errorf("failed to marshal event: %w", err)
	}

	err = natsManager.PublishWithHeader(channel, header, bytes)
	if err != nil {
		wideEvent.SetError("publish_failed", err.Error())
		return fmt.Errorf("failed to publish event to %s: %w", channel, err)
	}

	wideEvent.SetSuccess()
	return nil
}
