package wideevent

import (
	"context"
	"errors"
	"testing"

	natsgo "github.com/nats-io/nats.go"
)

type testContextKey struct{}

func TestWrapNATSHandler_SetsOperationBeforeHandler(t *testing.T) {
	var handlerEvent *WideEvent

	wrapped := WrapNATSHandler("*.server.*.status", "controller-status-handlers", "server_status", func(ctx context.Context, _ *natsgo.Msg) error {
		handlerEvent = MustFromContext(ctx)
		if handlerEvent.Operation != "server_status" {
			t.Fatalf("expected operation to be set before handler, got %q", handlerEvent.Operation)
		}
		if handlerEvent.Subject != "network.server.id.status" {
			t.Fatalf("expected actual message subject, got %q", handlerEvent.Subject)
		}
		return errors.New("boom")
	})

	wrapped(&natsgo.Msg{Subject: "network.server.id.status"})

	if handlerEvent == nil {
		t.Fatal("expected handler event to be captured")
	}
	if handlerEvent.Outcome != "error" {
		t.Fatalf("expected error outcome after handler failure, got %q", handlerEvent.Outcome)
	}
}

func TestWrapNATSHandlerWithContext_SetsOperationBeforeHandler(t *testing.T) {
	key := testContextKey{}
	parentCtx := context.WithValue(context.Background(), key, "value")
	var handlerEvent *WideEvent

	wrapped := WrapNATSHandlerWithContext(parentCtx, "*.player.login", "player-handlers", "player_login", func(ctx context.Context, _ *natsgo.Msg) error {
		handlerEvent = MustFromContext(ctx)
		if handlerEvent.Operation != "player_login" {
			t.Fatalf("expected operation to be set before handler, got %q", handlerEvent.Operation)
		}
		if handlerEvent.Subject != "network.player.login" {
			t.Fatalf("expected actual message subject, got %q", handlerEvent.Subject)
		}
		if got := ctx.Value(key); got != "value" {
			t.Fatalf("expected parent context value to propagate, got %v", got)
		}
		return nil
	})

	wrapped(&natsgo.Msg{Subject: "network.player.login"})

	if handlerEvent == nil {
		t.Fatal("expected handler event to be captured")
	}
	if handlerEvent.Outcome != "success" {
		t.Fatalf("expected success outcome after handler success, got %q", handlerEvent.Outcome)
	}
}
