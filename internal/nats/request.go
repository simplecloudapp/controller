package nats

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	natsgo "github.com/nats-io/nats.go"
)

// requestNetworkID accepts only subjects in a canonical network UUID's
// namespace. Application requests must never fall back to a global reply inbox.
func requestNetworkID(subject string) (string, error) {
	networkID, rest, _ := strings.Cut(subject, ".")
	parsed, err := uuid.Parse(networkID)
	if err != nil || parsed.String() != networkID || rest == "" {
		return "", fmt.Errorf("network request subject must begin with a canonical network UUID: %w", natsgo.ErrBadSubject)
	}
	return networkID, nil
}

// RequestWithContext sends a network-scoped request and waits for a reply until the context ends.
func (m *ConnectionManager) RequestWithContext(ctx context.Context, subject string, data []byte) (*natsgo.Msg, error) {
	if !m.nc.IsConnected() {
		return nil, fmt.Errorf("NATS connection not connected")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	networkID, err := requestNetworkID(subject)
	if err != nil {
		return nil, err
	}

	// Put the network first so legacy _INBOX.> subscriptions cannot see these
	// replies. The shared controller connection serves many networks, so its
	// connection-wide inbox prefix cannot select the correct network per request.
	inbox := networkID + "." + natsgo.NewInbox()
	subscription, err := m.nc.SubscribeSync(inbox)
	if err != nil {
		return nil, err
	}
	// Unsubscribe when the request ends instead of auto-unsubscribing after one
	// message: the client counts the broker's no-responders status as that
	// message and forgets the subscription, but the broker does not count it and
	// keeps the subscription until the connection closes. Connection shutdown may
	// already have removed it, so the error is ignored.
	defer func() { _ = subscription.Unsubscribe() }()

	if err := m.nc.PublishRequest(subject, inbox, data); err != nil {
		return nil, err
	}
	message, err := subscription.NextMsgWithContext(ctx)
	if errors.Is(err, natsgo.ErrBadSubscription) && (m.nc.IsDraining() || m.nc.IsClosed()) {
		// Drain closes this subscription before the connection; report the
		// closure itself, as the native request API does.
		return nil, natsgo.ErrConnectionClosed
	}
	return message, err
}
