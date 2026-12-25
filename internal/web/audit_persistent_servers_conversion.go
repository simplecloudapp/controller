package web

import (
	"context"
	"maps"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
)

// A conversion event records the deleted source like a delete does, and the
// new target's ID as changing from null.
var (
	serverGroupConvertAuditFields      = conversionAuditFields(serverGroupAuditFields, "persistent_server_id")
	persistentServerConvertAuditFields = conversionAuditFields(persistentServerAuditFields, "server_group_id")
)

func conversionAuditFields(sourceFields audit.FieldSpec, targetIDField string) audit.FieldSpec {
	fields := maps.Clone(sourceFields)
	fields[targetIDField] = audit.Record
	return fields
}

// serverGroupConversionAuditDraft describes converting source into the
// persistent server target. Unreadable source values are left out, so the
// event records only the target's ID; unreadable says why.
func serverGroupConversionAuditDraft(source db.ServerGroup, target db.PersistentServer) (draft audit.Draft, unreadable error) {
	draft = audit.Draft{
		Action:   audit.ActionServerGroupsConvertToPersistent,
		Resource: serverGroupAuditResource(source),
		After:    audit.Fields{"persistent_server_id": target.ID.String()},
		Fields:   serverGroupConvertAuditFields,
	}
	before, err := serverGroupAuditValues(source)
	if err != nil {
		return draft, unreadableAuditValues("before", err)
	}
	draft.Before = before
	return draft, nil
}

// persistentServerConversionAuditDraft describes converting source into the
// server group target; see serverGroupConversionAuditDraft.
func persistentServerConversionAuditDraft(source db.PersistentServer, target db.ServerGroup) (draft audit.Draft, unreadable error) {
	draft = audit.Draft{
		Action:   audit.ActionPersistentServersConvertToGroup,
		Resource: persistentServerAuditResource(source),
		After:    audit.Fields{"server_group_id": target.ID.String()},
		Fields:   persistentServerConvertAuditFields,
	}
	before, err := persistentServerAuditValues(source)
	if err != nil {
		return draft, unreadableAuditValues("before", err)
	}
	draft.Before = before
	return draft, nil
}

// recordGroupToPersistentAuditEvents records server_groups.convert_to_persistent
// on the source and persistent_servers.create on the target. Only a failure
// to record an event returns an error.
func (s *HTTPNetworkScopedRequest) recordGroupToPersistentAuditEvents(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	source db.ServerGroup,
	target db.PersistentServer,
) error {
	draft, unreadable := serverGroupConversionAuditDraft(source, target)
	noteUnreadableAuditValues(ctx, unreadable)
	if err := s.recordAuditEvent(ctx, queries, draft); err != nil {
		return err
	}
	return s.recordPersistentServerWriteAuditEvent(ctx, queries, audit.ActionPersistentServersCreate, nil, &target)
}

// recordPersistentToGroupAuditEvents records persistent_servers.convert_to_group
// on the source and server_groups.create on the target. Only a failure to
// record an event returns an error.
func (s *HTTPNetworkScopedRequest) recordPersistentToGroupAuditEvents(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	source db.PersistentServer,
	target db.ServerGroup,
) error {
	draft, unreadable := persistentServerConversionAuditDraft(source, target)
	noteUnreadableAuditValues(ctx, unreadable)
	if err := s.recordAuditEvent(ctx, queries, draft); err != nil {
		return err
	}
	return s.recordServerGroupWriteAuditEvent(ctx, queries, audit.ActionServerGroupsCreate, nil, &target)
}
