package nats

import (
	"errors"
	"net"
	"testing"

	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConnectionManagerDrainUnavailableConnection(t *testing.T) {
	for _, test := range []struct {
		name       string
		closeFirst bool
		wantErr    error
	}{
		{name: "closed", closeFirst: true, wantErr: natsgo.ErrConnectionClosed},
		{name: "reconnecting", wantErr: natsgo.ErrConnectionReconnecting},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Exercise a real client with a deterministic failed transport. This
			// covers unavailable-connection shutdown without a running broker.
			connection, err := natsgo.Connect(natsgo.DefaultURL,
				natsgo.SetCustomDialer(unavailableNATSDialer{}),
				natsgo.RetryOnFailedConnect(true),
			)
			require.NoError(t, err)
			manager := NewConnectionManager(connection)
			t.Cleanup(manager.Close)
			if test.closeFirst {
				manager.Close()
			} else {
				require.True(t, connection.IsReconnecting())
			}

			err = manager.Drain()

			require.ErrorIs(t, err, test.wantErr)
			assert.True(t, connection.IsClosed())
			manager.subscriptionsMutex.RLock()
			assert.Empty(t, manager.subscriptions)
			manager.subscriptionsMutex.RUnlock()
		})
	}
}

type unavailableNATSDialer struct{}

func (unavailableNATSDialer) Dial(_, _ string) (net.Conn, error) {
	return nil, errors.New("test NATS transport unavailable")
}
