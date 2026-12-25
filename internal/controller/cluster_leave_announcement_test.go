package controller

import (
	"testing"

	natsgo "github.com/nats-io/nats.go"
)

func TestClusterLeaveAnnouncementRequestsElectionFromLoop(t *testing.T) {
	subscriber := &recordingSubscriber{}
	loop := &recordingElectionRequester{}

	if err := SubscribeToClusterLeaveAnnouncements(subscriber, loop); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	subscriber.handler(&natsgo.Msg{Subject: subscriber.subject, Data: []byte("controller-1")})

	if subscriber.subject != "controller.cluster.left" {
		t.Fatalf("subject = %q; want controller.cluster.left", subscriber.subject)
	}
	if loop.requestCount != 1 {
		t.Fatalf("election requests = %d; want 1", loop.requestCount)
	}
}

type recordingElectionRequester struct {
	requestCount int
}

func (r *recordingElectionRequester) RequestElectionAfterClusterLeave() {
	r.requestCount++
}

type recordingSubscriber struct {
	subject string
	handler natsgo.MsgHandler
}

func (s *recordingSubscriber) Subscribe(subject string, handler natsgo.MsgHandler) (*natsgo.Subscription, error) {
	s.subject = subject
	s.handler = handler
	return &natsgo.Subscription{}, nil
}
