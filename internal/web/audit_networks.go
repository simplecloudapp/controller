package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// networkAuditFields is what network create, update, and delete events
// record.
var networkAuditFields = audit.FieldSpec{
	"name":         audit.Record,
	"display_name": audit.Record,
}

// apiKeyAuditFields is what API key events record: which key it was. The
// password and its hash are never recorded, not even as redacted fields.
var apiKeyAuditFields = audit.FieldSpec{
	"api_key_id":   audit.Record,
	"api_key_name": audit.Record,
}

// networkWriteAuditDraft describes a network create (before is nil), update,
// or delete (after is nil); at least one must be set. The resource name is
// the name after the write, or before it on delete.
func networkWriteAuditDraft(action audit.Action, before, after *db.McNetwork) audit.Draft {
	draft := audit.Draft{
		Action: action,
		Fields: networkAuditFields,
	}
	if before != nil {
		draft.Resource = networkAuditResource(*before)
		draft.Before = networkAuditValues(*before)
	}
	if after != nil {
		draft.Resource = networkAuditResource(*after)
		draft.After = networkAuditValues(*after)
	}
	return draft
}

func networkAuditValues(network db.McNetwork) audit.Fields {
	fields := audit.Fields{"name": network.Name}
	if network.DisplayName.Valid {
		fields["display_name"] = network.DisplayName.String
	}
	return fields
}

// apiKeyAuditDraft describes creating or deleting the API key with keyID and
// keyName in network, which is the event's resource. It takes only the key's
// ID and name, so the password and its hash cannot enter the draft.
func apiKeyAuditDraft(action audit.Action, network db.McNetwork, keyID pgtype.UUID, keyName pgtype.Text) audit.Draft {
	key := audit.Fields{"api_key_id": keyID.String()}
	if keyName.Valid {
		key["api_key_name"] = keyName.String
	}
	draft := audit.Draft{
		Action:   action,
		Resource: networkAuditResource(network),
		Fields:   apiKeyAuditFields,
	}
	if action == audit.ActionNetworksDeleteAPIKey {
		draft.Before = key
	} else {
		draft.After = key
	}
	return draft
}

// networkRegistrationAuditDrafts describes registering network together with
// its initial API key.
func networkRegistrationAuditDrafts(network db.McNetwork, key db.McNetworkPassword) []audit.Draft {
	return []audit.Draft{
		networkWriteAuditDraft(audit.ActionNetworksCreate, nil, &network),
		apiKeyAuditDraft(audit.ActionNetworksCreateAPIKey, network, key.ID, key.Name),
	}
}

func networkAuditResource(network db.McNetwork) audit.Resource {
	return audit.Resource{ID: network.ID.String(), Name: network.Name}
}

// recordNetworkWriteAuditEvent records a network update or delete; see
// networkWriteAuditDraft.
func (s *HTTPNetworkScopedRequest) recordNetworkWriteAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	action audit.Action,
	before, after *db.McNetwork,
) error {
	return s.recordAuditEvent(ctx, queries, networkWriteAuditDraft(action, before, after))
}

// recordAPIKeyAuditEvent records creating or deleting an API key of this
// request's network; see apiKeyAuditDraft. It reads the network with queries
// for the event's resource name.
func (s *HTTPNetworkScopedRequest) recordAPIKeyAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	action audit.Action,
	keyID pgtype.UUID,
	keyName pgtype.Text,
) error {
	network, err := queries.GetNetwork(ctx)
	if err != nil {
		return auditRecordFailure("record audit event: read network", err)
	}
	return s.recordAuditEvent(ctx, queries, apiKeyAuditDraft(action, network, keyID, keyName))
}

// recordNetworkRegistrationAuditEvents records that r's caller registered
// network with its initial API key, in network and with the registration's
// queries.
func (s *HTTPServer) recordNetworkRegistrationAuditEvents(
	r *http.Request,
	authResult AuthResult,
	queries networkRegistrationQueries,
	network db.McNetwork,
	key db.McNetworkPassword,
) error {
	scope, err := s.scopeFactory.ForNetworkUUID(network.ID)
	if err != nil {
		return auditRecordFailure("record audit events", err)
	}
	scoped := s.newNetworkScopedRequest(r, scope, authResult)
	if authResult.APIKeyID != "" {
		// An API key belongs to the network it authenticated against, not the
		// new one, so its name is looked up there.
		keyNetworkID, err := uuid.Parse(strings.TrimSpace(r.Header.Get("X-Network-ID")))
		if err != nil {
			return auditRecordFailure("record audit events", errAPIKeyNetworkUnknown)
		}
		keyScope, err := s.scopeFactory.ForNetworkUUID(pgtype.UUID{Bytes: keyNetworkID, Valid: true})
		if err != nil {
			return auditRecordFailure("record audit events", err)
		}
		if _, err := scoped.resolveAuditActor(r.Context(), queries.InTransaction(keyScope.Queries())); err != nil {
			return auditRecordFailure("record audit events", err)
		}
	}
	return scoped.recordAuditEvents(r.Context(), queries.InTransaction(scope.Queries()), networkRegistrationAuditDrafts(network, key))
}

// errAPIKeyNetworkUnknown reports an API key whose network cannot be read
// from the request, so its name cannot be looked up.
var errAPIKeyNetworkUnknown = fmt.Errorf("%w: the API key's network ID is not a UUID", audit.ErrUnknownActor)
