package nats

import (
	"strings"

	"controller-v2/internal/wideevent"
	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
)

// isReplySubjectAllowed reports whether the controller may respond to reply
// for a message a client published on subject.
//
// The broker checks the subject a client publishes to, but not the reply
// subject it attaches, and the controller's connection may publish anywhere.
// Clients can only publish below their own network, so the first token of
// subject is the sender's network, and replies must stay in its inbox. Clients
// that predate network-scoped inboxes still use the legacy global inbox.
func isReplySubjectAllowed(subject, reply string) bool {
	if reply == "" {
		return true
	}
	const legacyInboxPrefix = "_INBOX."
	if strings.HasPrefix(reply, legacyInboxPrefix) {
		return true
	}
	senderNetwork, _, _ := strings.Cut(subject, ".")
	senderInboxPrefix := senderNetwork + "._INBOX."
	return strings.HasPrefix(reply, senderInboxPrefix)
}

// newReplyGuardedHandler returns a handler that passes messages to handler
// only when isReplySubjectAllowed accepts their reply subject. It drops every
// other message and reports it as a wide event.
func newReplyGuardedHandler(queueGroup string, handler SubscriptionHandler) SubscriptionHandler {
	return func(msg *natsgo.Msg) {
		if isReplySubjectAllowed(msg.Subject, msg.Reply) {
			handler(msg)
			return
		}

		event := wideevent.NewNATSEvent(msg.Subject, queueGroup)
		event.Operation = "drop_foreign_reply"
		event.Add(zap.String("reply_subject", msg.Reply))
		event.SetClientError("reply subject is outside the sender's network inbox")
		wideevent.Emit(event)
	}
}
