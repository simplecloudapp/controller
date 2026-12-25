package networkstate

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

type capturingSubscriber struct {
	subject string
	handler natsgo.MsgHandler
}

func (s *capturingSubscriber) Subscribe(subject string, handler natsgo.MsgHandler) (*natsgo.Subscription, error) {
	s.subject = subject
	s.handler = handler
	return nil, nil
}

func TestAnnouncementOfANetworkIDReachesTheRelay(t *testing.T) {
	subscriber := &capturingSubscriber{}
	announcedNetworkIDs := make(chan pgtype.UUID, 1)
	require.NoError(t, SubscribeToChangeAnnouncements(subscriber, announcedNetworkIDs))

	subscriber.handler(&natsgo.Msg{Subject: subscriber.subject, Data: networkA.Bytes[:]})

	require.Equal(t, "controller.network-state.changed", changeAnnouncementSubject,
		"the NATS permission tests check that no network credential reaches this subject")
	require.Equal(t, changeAnnouncementSubject, subscriber.subject)
	require.Equal(t, networkA, <-announcedNetworkIDs)
}

func TestAnnouncementThatFindsTheRelayBusyIsDropped(t *testing.T) {
	subscriber := &capturingSubscriber{}
	announcedNetworkIDs := make(chan pgtype.UUID, 1)
	require.NoError(t, SubscribeToChangeAnnouncements(subscriber, announcedNetworkIDs))
	announcedNetworkIDs <- networkB

	subscriber.handler(&natsgo.Msg{Subject: subscriber.subject, Data: networkA.Bytes[:]})

	require.Equal(t, networkB, <-announcedNetworkIDs)
	require.Empty(t, announcedNetworkIDs)
}

func TestAnnouncementWithoutANetworkIDIsDropped(t *testing.T) {
	subscriber := &capturingSubscriber{}
	announcedNetworkIDs := make(chan pgtype.UUID, 1)
	require.NoError(t, SubscribeToChangeAnnouncements(subscriber, announcedNetworkIDs))

	subscriber.handler(&natsgo.Msg{Subject: subscriber.subject, Data: []byte("not an id")})

	require.Empty(t, announcedNetworkIDs)
}
