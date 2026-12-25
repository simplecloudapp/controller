//go:build integration

package testsupport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/nats-io/nats.go"
)

// connectTestNATS waits for a successful protocol handshake, since an open
// container port can still close a connection before NATS sends its INFO message.
func connectTestNATS(ctx context.Context, connectionURL string) (*nats.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, containerWait)
	defer cancel()
	deadline, _ := ctx.Deadline()
	var lastErr error
	attempts := 0
	for ctx.Err() == nil {
		// NATS applies this timeout separately to dialing and the handshake.
		attemptTimeout := min(time.Second, time.Until(deadline)/2)
		if attemptTimeout <= 0 {
			lastErr = errors.Join(context.DeadlineExceeded, lastErr)
			break
		}
		attempts++
		conn, err := nats.Connect(
			connectionURL,
			nats.Name("controller integration tests"),
			nats.Timeout(attemptTimeout),
		)
		if err == nil {
			if ctx.Err() == nil {
				return conn, nil
			}
			conn.Close()
			break
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
		if !isTransientNATSStartupError(err) {
			return nil, err
		}

		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	return nil, fmt.Errorf("NATS not ready after %d attempts: %w", attempts, errors.Join(ctx.Err(), lastErr))
}

func isTransientNATSStartupError(err error) bool {
	var networkErr net.Error
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, nats.ErrNoServers) || errors.Is(err, nats.ErrTimeout) ||
		errors.As(err, &networkErr)
}
