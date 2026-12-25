package wideevent

import (
	"context"

	natsgo "github.com/nats-io/nats.go"
)

// NATSHandlerFunc is a NATS message handler that accepts a context (with WideEvent).
type NATSHandlerFunc func(ctx context.Context, msg *natsgo.Msg) error

// WrapNATSHandler wraps a NATS handler function to create and emit wide events.
// The returned function matches the signature expected by NATS subscriptions.
//
// Example usage:
//
//	natsManager.QueueSubscribe("*.server.*.status", "controller-status-handlers",
//	    wideevent.WrapNATSHandler("*.server.*.status", "controller-status-handlers", "server_status", func(ctx context.Context, msg *natsgo.Msg) error {
//	        event := wideevent.FromContext(ctx)
//	        event.MessageType = "ServerStatusEvent"
//	        // ... handler logic ...
//	        return nil
//	    }))
func WrapNATSHandler(subject, queueGroup, operation string, handler NATSHandlerFunc) func(msg *natsgo.Msg) {
	return func(msg *natsgo.Msg) {
		event := newWrappedNATSEvent(subject, queueGroup, operation, msg)

		// Create context with the event
		ctx := WithEvent(context.Background(), event)

		// Call the handler
		err := handler(ctx, msg)

		// Set outcome based on error
		if err != nil {
			event.SetError("handler_error", err.Error())
		} else {
			event.SetSuccess()
		}

		// Emit the event
		Emit(event)
	}
}

// WrapNATSHandlerWithContext is like WrapNATSHandler but accepts a parent context.
// This is useful when you need to pass down cancellation or other context values.
func WrapNATSHandlerWithContext(parentCtx context.Context, subject, queueGroup, operation string, handler NATSHandlerFunc) func(msg *natsgo.Msg) {
	return func(msg *natsgo.Msg) {
		event := newWrappedNATSEvent(subject, queueGroup, operation, msg)

		// Create context with the event, using parent context
		ctx := WithEvent(parentCtx, event)

		// Call the handler
		err := handler(ctx, msg)

		// Set outcome based on error
		if err != nil {
			event.SetError("handler_error", err.Error())
		} else {
			event.SetSuccess()
		}

		// Emit the event
		Emit(event)
	}
}

func newWrappedNATSEvent(subject, queueGroup, operation string, msg *natsgo.Msg) *WideEvent {
	event := NewNATSEvent(subject, queueGroup)
	event.Operation = operation

	// Use the actual subject from the message if available (for wildcards)
	if msg.Subject != "" {
		event.Subject = msg.Subject
	}

	return event
}
