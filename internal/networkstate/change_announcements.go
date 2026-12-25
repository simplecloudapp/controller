package networkstate

import (
	"controller-v2/internal/logger"

	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
)

// changeAnnouncementSubject lies outside every network's subjects, so no
// network credential can publish or subscribe on it.
const changeAnnouncementSubject = "controller.network-state.changed"

type announcementSubscriber interface {
	Subscribe(subject string, handler natsgo.MsgHandler) (*natsgo.Subscription, error)
}

// SubscribeToChangeAnnouncements sends the network id of every announcement
// on announcedNetworkIDs. An announcement that finds it full is dropped; the
// relay's timed round covers it.
//
// The subscription has no queue group, unlike the controller's others: every
// controller must hear each announcement, because only the network's owner
// runs a round for it.
func SubscribeToChangeAnnouncements(connection announcementSubscriber, announcedNetworkIDs chan<- pgtype.UUID) error {
	_, err := connection.Subscribe(changeAnnouncementSubject, func(message *natsgo.Msg) {
		if len(message.Data) != 16 {
			logger.Warn("network state change announcement without a network id",
				zap.Int("payload_bytes", len(message.Data)))
			return
		}
		select {
		case announcedNetworkIDs <- pgtype.UUID{Bytes: [16]byte(message.Data), Valid: true}:
		default:
		}
	})
	return err
}
