// Package wideevent builds and emits one context-rich event per controller operation.
package wideevent

import (
	"context"
)

// contextKey is a private type for context keys to avoid collisions.
type contextKey struct{}

// eventKey is the context key for storing WideEvent.
var eventKey = contextKey{}

// WithEvent returns a new context with the WideEvent attached.
func WithEvent(ctx context.Context, event *WideEvent) context.Context {
	return context.WithValue(ctx, eventKey, event)
}

// FromContext retrieves the WideEvent from the context.
// Returns nil if no event is found.
func FromContext(ctx context.Context) *WideEvent {
	event, ok := ctx.Value(eventKey).(*WideEvent)
	if !ok {
		return nil
	}
	return event
}

// MustFromContext retrieves the WideEvent from the context.
// Panics if no event is found. Use this only when you're certain the event exists.
func MustFromContext(ctx context.Context) *WideEvent {
	event := FromContext(ctx)
	if event == nil {
		panic("wideevent: no WideEvent in context")
	}
	return event
}
