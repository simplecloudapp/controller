package networkstate

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestQueuedAnnouncementsAreTakenAndMatchedAgainstOwnedNetworks(t *testing.T) {
	tests := []struct {
		name   string
		first  pgtype.UUID
		queued []pgtype.UUID
		want   bool
	}{
		{name: "owned network", first: networkA, want: true},
		{name: "other controller's network", first: networkB, want: false},
		{name: "owned network queued behind another", first: networkB, queued: []pgtype.UUID{networkC, networkA}, want: true},
		{name: "only other networks queued", first: networkB, queued: []pgtype.UUID{networkC}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			relay := &Relay{ownedNetworkIDs: map[[16]byte]bool{networkA.Bytes: true}}
			announcedNetworkIDs := make(chan pgtype.UUID, len(test.queued))
			for _, networkID := range test.queued {
				announcedNetworkIDs <- networkID
			}

			queuedNetworkIDs := takeQueuedAnnouncements(test.first, announcedNetworkIDs)
			ownsAny := relay.ownsAny(queuedNetworkIDs)

			require.Equal(t, test.want, ownsAny)
			require.Empty(t, announcedNetworkIDs, "one round covers every queued announcement")
		})
	}
}
