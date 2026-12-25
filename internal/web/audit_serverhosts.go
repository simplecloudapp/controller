package web

import (
	"context"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
)

// serverhostAuditFields is what serverhost register, update, deactivate,
// reactivate, and delete events record: the settings users choose. State the
// serverhost reports itself, such as versions, resources, keep-alives, and
// gateway connections, is not recorded. The custom URL is redacted because it
// may carry credentials.
var serverhostAuditFields = audit.FieldSpec{
	"host_name":              audit.Record,
	"maximum_memory":         audit.Record,
	"serverhost_access_mode": audit.Record,
	"serverhost_custom_url":  audit.Redact,
	"deactivated":            audit.Record,
}

// serverhostDeactivationAuditAction returns the action for setting a
// serverhost's deactivated flag to deactivated.
func serverhostDeactivationAuditAction(deactivated bool) audit.Action {
	if deactivated {
		return audit.ActionServerhostsDeactivate
	}
	return audit.ActionServerhostsReactivate
}

// serverhostWriteAuditDraft describes a register (before is nil), update,
// deactivation, reactivation, or delete (after is nil) of a serverhost; at
// least one must be set. The resource name is the host name after the write,
// or before it on delete.
func serverhostWriteAuditDraft(action audit.Action, before, after *db.Serverhost) audit.Draft {
	draft := audit.Draft{
		Action: action,
		Fields: serverhostAuditFields,
	}
	if after != nil {
		draft.Resource = serverhostAuditResource(*after)
	} else if before != nil {
		draft.Resource = serverhostAuditResource(*before)
	}
	if before != nil {
		draft.Before = serverhostAuditValues(*before)
	}
	if after != nil {
		draft.After = serverhostAuditValues(*after)
	}
	return draft
}

// serverhostAuditValues returns a stored serverhost's values keyed by the
// names in serverhostAuditFields. The custom URL is redacted there, so events
// record only that it changed; an absent one is left out and compares as
// null.
func serverhostAuditValues(serverhost db.Serverhost) audit.Fields {
	values := audit.Fields{
		"host_name":              serverhost.HostName,
		"maximum_memory":         serverhost.MaximumMemory,
		"serverhost_access_mode": serverhost.ServerhostAccessMode,
		"deactivated":            serverhost.DeactivatedAt.Valid,
	}
	if serverhost.ServerhostCustomUrl.Valid {
		values["serverhost_custom_url"] = serverhost.ServerhostCustomUrl.String
	}
	return values
}

// encryptionKeyAuditFields is what registering the network encryption key
// records: only that a public key was set, never the key.
var encryptionKeyAuditFields = audit.FieldSpec{
	"public_key_pem": audit.Redact,
}

// encryptionKeyAuditDraft describes registering the network's encryption key.
// The resource is the serverhost that registered it. A request that names no
// serverhost records the network ID instead, because the key belongs to the
// network and there is no serverhost to name.
func encryptionKeyAuditDraft(networkID string, serverhost *db.Serverhost) audit.Draft {
	resource := audit.Resource{ID: networkID}
	if serverhost != nil {
		resource = serverhostAuditResource(*serverhost)
	}
	return audit.Draft{
		Action:   audit.ActionServerhostsRegisterEncryptionKey,
		Resource: resource,
		// A stand-in, so the key never enters the draft.
		After:  audit.Fields{"public_key_pem": auditStoredValue},
		Fields: encryptionKeyAuditFields,
	}
}

// serverhostRestartAuditDraft describes asking a serverhost to restart, which
// records no fields.
func serverhostRestartAuditDraft(serverhost db.Serverhost) audit.Draft {
	return audit.Draft{
		Action:   audit.ActionServerhostsRestart,
		Resource: serverhostAuditResource(serverhost),
	}
}

func serverhostAuditResource(serverhost db.Serverhost) audit.Resource {
	return audit.Resource{ID: serverhost.ID.String(), Name: serverhost.HostName}
}

// recordEncryptionKeyAuditEvent records that the network's encryption key was
// registered, by serverhost if the request named one.
func (s *HTTPNetworkScopedRequest) recordEncryptionKeyAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	serverhost *db.Serverhost,
) error {
	return s.recordAuditEvent(ctx, queries, encryptionKeyAuditDraft(s.networkID, serverhost))
}

// recordServerhostWriteAuditEvent records a serverhost register, update,
// deactivation, or delete; see serverhostWriteAuditDraft.
func (s *HTTPNetworkScopedRequest) recordServerhostWriteAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	action audit.Action,
	before, after *db.Serverhost,
) error {
	return s.recordAuditEvent(ctx, queries, serverhostWriteAuditDraft(action, before, after))
}

// recordServerhostRestartAuditEvents records one restart per serverhost, with
// one insert for all of them.
func (s *HTTPNetworkScopedRequest) recordServerhostRestartAuditEvents(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	serverhosts []db.Serverhost,
) error {
	drafts := make([]audit.Draft, len(serverhosts))
	for i, serverhost := range serverhosts {
		drafts[i] = serverhostRestartAuditDraft(serverhost)
	}
	return s.recordAuditEvents(ctx, queries, drafts)
}
