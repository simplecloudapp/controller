package nats

import (
	"fmt"
	"strings"

	"github.com/nats-io/jwt/v2"
)

// InboxMode controls whether network-password clients keep legacy global inbox
// access; JWT clients never have it. Its zero value preserves deployed clients
// during the migration.
type InboxMode string

// Compatibility keeps the legacy password _INBOX.> grants; strict removes them.
const (
	InboxModeCompatibility InboxMode = "compatibility"
	InboxModeStrict        InboxMode = "strict"
)

// ParseInboxMode validates startup configuration. An empty value is compatibility.
func ParseInboxMode(value string) (InboxMode, error) {
	switch mode := InboxMode(strings.TrimSpace(value)); mode {
	case "", InboxModeCompatibility:
		return InboxModeCompatibility, nil
	case InboxModeStrict:
		return InboxModeStrict, nil
	default:
		return "", fmt.Errorf("NATS_INBOX_MODE must be compatibility or strict")
	}
}

func (m InboxMode) apply(permissions jwt.Permissions) jwt.Permissions {
	if m != InboxModeStrict {
		return permissions
	}
	permissions.Pub.Allow = withoutLegacyInbox(permissions.Pub.Allow)
	permissions.Sub.Allow = withoutLegacyInbox(permissions.Sub.Allow)
	return permissions
}

func withoutLegacyInbox(subjects jwt.StringList) jwt.StringList {
	filtered := make(jwt.StringList, 0, len(subjects))
	for _, subject := range subjects {
		if subject != inboxSubject {
			filtered = append(filtered, subject)
		}
	}
	return filtered
}
