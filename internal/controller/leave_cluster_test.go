package controller

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestLeaveClusterThatFailsAnnouncesNothing(t *testing.T) {
	database := failingTransactionBeginner{err: errors.New("database unavailable")}
	publisher := &recordingPublisher{}

	err := NewClusterLeaver(database, publisher, "controller-1").LeaveCluster(t.Context())

	if err == nil {
		t.Fatal("leave cluster succeeded; want the begin error")
	}
	if len(publisher.messages) != 0 {
		t.Fatalf("published %v; want nothing", publisher.messages)
	}
}

type failingTransactionBeginner struct {
	err error
}

func (b failingTransactionBeginner) Begin(context.Context) (pgx.Tx, error) {
	return nil, b.err
}

type publishedMessage struct {
	subject string
	data    string
}

type recordingPublisher struct {
	messages     []publishedMessage
	publishError error
}

func (p *recordingPublisher) Publish(subject string, data []byte) error {
	p.messages = append(p.messages, publishedMessage{subject: subject, data: string(data)})
	return p.publishError
}
