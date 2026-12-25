package nats

import (
	"testing"

	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestRequestNetworkID(t *testing.T) {
	const networkID = "d5e22b43-d695-4e21-9f0b-9bdb84b3ca69"
	for _, subject := range []string{
		networkID + ".serverhost.host.start",
		networkID + ".server.server.presence.compare",
		networkID + ".player.player.kick",
	} {
		t.Run(subject, func(t *testing.T) {
			got, err := requestNetworkID(subject)
			require.NoError(t, err)
			require.Equal(t, networkID, got)
		})
	}
	for _, subject := range []string{
		"", "_INBOX.random", "$SYS.REQ.SERVER.PING", "network.server.start",
		networkID, networkID + ".",
		"D5E22B43-D695-4E21-9F0B-9BDB84B3CA69.server.start",
		"d5e22b43d6954e219f0b9bdb84b3ca69.server.start",
	} {
		t.Run(subject, func(t *testing.T) {
			got, err := requestNetworkID(subject)
			require.ErrorIs(t, err, natsgo.ErrBadSubject)
			require.Empty(t, got)
		})
	}
}
