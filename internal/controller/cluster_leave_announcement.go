package controller

import (
	"controller-v2/internal/logger"

	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
)

// Network credentials may publish and subscribe only below their network's ID,
// which is a UUID, and in the global inbox "_INBOX.>". This subject is in
// neither, so only controllers can send or receive announcements.
const clusterLeaveAnnouncementSubject = "controller.cluster.left"

type announcementPublisher interface {
	Publish(subject string, data []byte) error
}

type announcementSubscriber interface {
	Subscribe(subject string, handler natsgo.MsgHandler) (*natsgo.Subscription, error)
}

// electionRequester is the controller loop, which runs the election that a
// cluster leave announcement asks for.
type electionRequester interface {
	RequestElectionAfterClusterLeave()
}

// SubscribeToClusterLeaveAnnouncements requests an election from loop for each
// announced cluster leave. The subscription has no queue group: every
// controller must hear the announcement, because no subscriber knows which one
// will be leader after its election.
func SubscribeToClusterLeaveAnnouncements(subscriber announcementSubscriber, loop electionRequester) error {
	_, err := subscriber.Subscribe(clusterLeaveAnnouncementSubject, func(msg *natsgo.Msg) {
		logger.Info("Controller left the cluster", zap.String("left_controller_id", string(msg.Data)))
		loop.RequestElectionAfterClusterLeave()
	})
	return err
}
