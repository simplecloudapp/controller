package player

import (
	"context"
	"fmt"
	"time"

	natsgo "github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

// proxyRequestTimeout bounds one request to the proxy that holds a player.
const proxyRequestTimeout = 10 * time.Second

// ProxyRequester sends NATS requests. nats.ConnectionManager implements it.
type ProxyRequester interface {
	RequestWithContext(ctx context.Context, subject string, data []byte) (*natsgo.Msg, error)
}

// RequestFromProxy sends request to subject, waits up to proxyRequestTimeout
// for the reply, and decodes the reply into response.
func RequestFromProxy(
	ctx context.Context,
	requester ProxyRequester,
	subject string,
	request proto.Message,
	response proto.Message,
) error {
	data, err := proto.Marshal(request)
	if err != nil {
		return fmt.Errorf("failed to marshal request: %w", err)
	}

	requestCtx, cancel := context.WithTimeout(ctx, proxyRequestTimeout)
	defer cancel()

	msg, err := requester.RequestWithContext(requestCtx, subject, data)
	if err != nil {
		return fmt.Errorf("NATS request failed: %w", err)
	}

	err = proto.Unmarshal(msg.Data, response)
	if err != nil {
		return fmt.Errorf("failed to unmarshal response: %w", err)
	}
	return nil
}
