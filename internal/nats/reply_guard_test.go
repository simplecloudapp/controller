package nats

import (
	"testing"

	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestReplySubjectMustStayInTheSenderNetworkInbox(t *testing.T) {
	const statusSubject = inboxNetworkA + ".server.status-server.status"
	tests := []struct {
		name    string
		reply   string
		allowed bool
	}{
		{name: "no reply", reply: "", allowed: true},
		{name: "legacy inbox", reply: "_INBOX.abc.1", allowed: true},
		{name: "sender network inbox", reply: inboxNetworkA + "._INBOX.abc.1", allowed: true},
		{name: "other network inbox", reply: inboxNetworkB + "._INBOX.abc.1", allowed: false},
		{name: "other network event", reply: inboxNetworkB + ".server.victim.stopped", allowed: false},
		{name: "sender network event", reply: inboxNetworkA + ".server.victim.stop", allowed: false},
		{name: "sender network without inbox token boundary", reply: inboxNetworkA + "._INBOXED.abc", allowed: false},
		{name: "network sharing the sender prefix", reply: inboxNetworkA + "0._INBOX.abc", allowed: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.allowed, isReplySubjectAllowed(statusSubject, test.reply))
		})
	}
}

func TestReplyGuardedHandlerDropsForeignReplies(t *testing.T) {
	var handledReplies []string
	handler := newReplyGuardedHandler("status-handlers", func(msg *natsgo.Msg) {
		handledReplies = append(handledReplies, msg.Reply)
	})
	foreignReplyMessage := &natsgo.Msg{Subject: inboxNetworkA + ".server.x.status", Reply: inboxNetworkB + ".server.x.stopped"}
	ownInboxMessage := &natsgo.Msg{Subject: inboxNetworkA + ".server.x.status", Reply: inboxNetworkA + "._INBOX.abc"}

	handler(foreignReplyMessage)
	handler(ownInboxMessage)

	require.Equal(t, []string{ownInboxMessage.Reply}, handledReplies)
}
