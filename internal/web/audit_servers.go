package web

import (
	"context"
	"fmt"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	networkutil "controller-v2/internal/network/util"
	serverpkg "controller-v2/internal/server"
)

// serverAuditFields is what server update and delete events record, by the
// snake_case names the server API uses. Runtime observations such as player
// count and CPU usage are not recorded, and neither are properties or the
// lifecycle state: game plugins write those every round.
var serverAuditFields = audit.FieldSpec{
	"server_group_id":      audit.Record,
	"persistent_server_id": audit.Record,
	"serverhost_id":        audit.Record,
	"numerical_id":         audit.Record,
	"ip":                   audit.Record,
	"port":                 audit.Record,
	"min_memory":           audit.Record,
	"max_memory":           audit.Record,
	"max_players":          audit.Record,
}

// serverWriteAuditDraft describes an update or delete (after is nil) of a
// server named name; at least one of before and after must be set.
func serverWriteAuditDraft(action audit.Action, name string, before, after *db.Server) audit.Draft {
	resource := func(server db.Server) audit.Resource { return serverAuditResource(server, name) }
	values := func(server db.Server) (audit.Fields, error) { return serverAuditValues(server), nil }
	// Server values always decode, so nothing is ever unreadable.
	draft, _ := writeAuditDraft(action, serverAuditFields,
		before, after, resource, values)
	return draft
}

// serverActionAuditDraft describes an execute action on a server named name
// that records no parameters.
func serverActionAuditDraft(action audit.Action, name string, server db.Server) audit.Draft {
	return audit.Draft{
		Action:   action,
		Resource: serverAuditResource(server, name),
	}
}

// serverWorkflowAuditDraft describes a manual workflow run on a server named
// name. The workflow ID is recorded as changing from null.
func serverWorkflowAuditDraft(name string, server db.Server, workflowID string) audit.Draft {
	draft := serverActionAuditDraft(audit.ActionServersRunWorkflow, name, server)
	draft.After = audit.Fields{"workflow_id": workflowID}
	draft.Fields = workflowAuditFields
	return draft
}

func serverAuditResource(server db.Server, name string) audit.Resource {
	return audit.Resource{ID: server.ID.String(), Name: name}
}

// serverAuditValues returns a stored server's values keyed by the names in
// serverAuditFields. Absent optional values are left out, so they compare as
// null.
func serverAuditValues(server db.Server) audit.Fields {
	values := audit.Fields{
		"numerical_id": server.NumericalID,
		"min_memory":   server.MinMemory,
		"max_memory":   server.MaxMemory,
		"max_players":  server.MaxPlayers,
	}
	if server.ServerGroupID.Valid {
		values["server_group_id"] = server.ServerGroupID.String()
	}
	if server.PersistentServerID.Valid {
		values["persistent_server_id"] = server.PersistentServerID.String()
	}
	if server.ServerhostID.Valid {
		values["serverhost_id"] = server.ServerhostID.String()
	}
	if server.Ip.Valid {
		values["ip"] = server.Ip.String
	}
	if server.Port.Valid {
		values["port"] = server.Port.Int64
	}
	return values
}

// lookUpServerAuditName reads the names a server's cloud name is built from.
// An owner that no longer exists falls back to the numerical ID; other lookup
// failures return an error.
func lookUpServerAuditName(ctx context.Context, queries dbscope.NetworkQueries, server db.Server) (string, error) {
	var groupName, persistentServerName string
	if server.ServerGroupID.Valid {
		group, err := queries.GetServerGroup(ctx, server.ServerGroupID)
		if err != nil && !isNoRows(err) {
			return "", fmt.Errorf("look up server group name: %w", err)
		}
		groupName = group.Name
	} else if server.PersistentServerID.Valid {
		persistentServer, err := queries.GetPersistentServer(ctx, server.PersistentServerID)
		if err != nil && !isNoRows(err) {
			return "", fmt.Errorf("look up persistent server name: %w", err)
		}
		persistentServerName = persistentServer.Name
	}
	return networkutil.FormatServerName(groupName, persistentServerName, server.NumericalID), nil
}

// recordServerWriteAuditEvent records a server update or delete; see
// serverWriteAuditDraft. Only a failure to look up the server's name or to
// record the event returns an error, which matches errAuditRecordFailed.
func (s *HTTPNetworkScopedRequest) recordServerWriteAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	action audit.Action,
	before, after *db.Server,
) error {
	server := after
	if server == nil {
		server = before
	}
	name, err := lookUpServerAuditName(ctx, queries, *server)
	if err != nil {
		return auditRecordFailure("record audit event", err)
	}
	return s.recordAuditEvent(ctx, queries, serverWriteAuditDraft(action, name, before, after))
}

// recordServerActionAuditEvent records the execute action that draft builds
// for server once the server's name is known. Only a failure to look up the
// name or to record the event returns an error, which matches
// errAuditRecordFailed.
func (s *HTTPNetworkScopedRequest) recordServerActionAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	server db.Server,
	draft func(name string) audit.Draft,
) error {
	name, err := lookUpServerAuditName(ctx, queries, server)
	if err != nil {
		return auditRecordFailure("record audit event", err)
	}
	return s.recordAuditEvent(ctx, queries, draft(name))
}

// serverStopAuditAcceptance returns a stop acceptance that records the
// server's stop event in the transaction moving it to STOPPING. If recording
// fails, StopServer returns an error that matches errAuditRecordFailed.
func (s *HTTPNetworkScopedRequest) serverStopAuditAcceptance(ctx context.Context) *serverpkg.StopAcceptance {
	return &serverpkg.StopAcceptance{
		InTransaction: s.withNetworkTransaction,
		Accept: func(queries dbscope.NetworkQueries, server db.Server) error {
			return s.recordServerActionAuditEvent(ctx, queries, server, func(name string) audit.Draft {
				return serverActionAuditDraft(audit.ActionServersStop, name, server)
			})
		},
	}
}

// recordServerWorkflowAuditEvent records that a manual workflow run on server
// was accepted.
func (s *HTTPNetworkScopedRequest) recordServerWorkflowAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	server db.Server,
	workflowID string,
) error {
	return s.recordServerActionAuditEvent(ctx, queries, server, func(name string) audit.Draft {
		return serverWorkflowAuditDraft(name, server, workflowID)
	})
}

// recordServerCommandAuditEvent records that a console command for server was
// accepted. The command itself is never recorded: console commands can hold
// passwords.
func (s *HTTPNetworkScopedRequest) recordServerCommandAuditEvent(ctx context.Context, queries dbscope.NetworkQueries, server db.Server) error {
	return s.recordServerActionAuditEvent(ctx, queries, server, func(name string) audit.Draft {
		return serverActionAuditDraft(audit.ActionServersSendCommand, name, server)
	})
}
