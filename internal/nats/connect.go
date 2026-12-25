package nats

import (
	"controller-v2/internal/logger"
	"fmt"
	"time"

	natsgo "github.com/nats-io/nats.go"
)

// Connect opens the controller's NATS connection to natsURL, authenticated
// with the nkey seed in natsUserNKeyFile.
func Connect(natsURL, natsUserNKeyFile string) (*ConnectionManager, error) {
	opt, err := natsgo.NkeyOptionFromSeed(natsUserNKeyFile)
	if err != nil {
		return nil, fmt.Errorf("create nkey option from seed: %w", err)
	}

	reconnectDelay := func(attempts int) time.Duration {
		if attempts <= 1 {
			return 2 * time.Second
		}
		delay := time.Duration(attempts) * 2 * time.Second
		if delay > 30*time.Second {
			delay = 30 * time.Second
		}
		return delay
	}

	opts := []natsgo.Option{
		opt,
		// Synchronous subscriptions are single-reply application inboxes. Avoid
		// allocating the client's default 65,536-message buffer for each request.
		natsgo.SyncQueueLen(1),
		natsgo.MaxReconnects(-1),
		natsgo.ReconnectWait(2 * time.Second),
		natsgo.ReconnectBufSize(8 * 1024 * 1024),
		natsgo.CustomReconnectDelay(reconnectDelay),
	}

	nc, err := natsgo.Connect(natsURL, opts...)
	if err != nil {
		return nil, fmt.Errorf("connect to NATS server: %w", err)
	}

	logger.InfoWithField("Connected to NATS server", "server", nc.ConnectedServerName())
	return NewConnectionManager(nc), nil
}
