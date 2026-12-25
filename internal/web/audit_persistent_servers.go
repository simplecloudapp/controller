package web

import (
	"context"
	"encoding/json"
	"errors"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
)

// persistentServerAuditFields is what persistent server create, update, and
// delete events record. Fields inside the API's nested objects use dotted
// paths of their JSON names, for example "workflows.manual". Plugins attached
// on create are not recorded, and neither are properties: they change too
// often.
var persistentServerAuditFields = audit.FieldSpec{
	"name":                 audit.Record,
	"type":                 audit.Record,
	"min_memory":           audit.Record,
	"max_memory":           audit.Record,
	"max_players":          audit.Record,
	"priority":             audit.Record,
	"tags":                 audit.Record,
	"active":               audit.Record,
	"serverhost_id":        audit.Record,
	"workflows.when.start": audit.Record,
	"workflows.when.stop":  audit.Record,
	"workflows.manual":     audit.Record,
	"source.type":          audit.Record,
	"source.blueprint":     audit.Record,
	// An image reference may embed registry credentials.
	"source.image": audit.Redact,
}

// errPersistentServerWorkflowsUnreadable names what is unreadable but never
// wraps the decoder's error, which can quote the stored value.
var errPersistentServerWorkflowsUnreadable = errors.New("persistent server workflows config is unreadable")

// persistentServerWriteAuditDraft describes a create (before is nil), update,
// or delete (after is nil) of a persistent server; at least one must be set.
// The resource name is the server's name after the write, or before it on
// delete.
//
// Unreadable values never block the write; see writeAuditDraft.
func persistentServerWriteAuditDraft(action audit.Action, before, after *db.PersistentServer) (draft audit.Draft, unreadable error) {
	return writeAuditDraft(action, persistentServerAuditFields,
		before, after, persistentServerAuditResource, persistentServerAuditValues)
}

// persistentServerWorkflowAuditDraft describes a manual workflow run on a
// persistent server. The workflow ID is recorded as changing from null.
func persistentServerWorkflowAuditDraft(server db.PersistentServer, workflowID string) audit.Draft {
	return audit.Draft{
		Action:   audit.ActionPersistentServersRunWorkflow,
		Resource: persistentServerAuditResource(server),
		After:    audit.Fields{"workflow_id": workflowID},
		Fields:   workflowAuditFields,
	}
}

func persistentServerAuditResource(server db.PersistentServer) audit.Resource {
	return audit.Resource{ID: server.ID.String(), Name: server.Name}
}

// persistentServerAuditValues returns a stored persistent server's values
// keyed by the names in persistentServerAuditFields, decoded the way the API
// returns them. Absent optional values are left out, so they compare as null.
func persistentServerAuditValues(server db.PersistentServer) (audit.Fields, error) {
	var workflows models.WorkflowsConfig
	if err := json.Unmarshal(server.WorkflowsConfig, &workflows); err != nil {
		return nil, errPersistentServerWorkflowsUnreadable
	}

	values := audit.Fields{
		"name":                 server.Name,
		"type":                 server.Type,
		"min_memory":           server.MinMemory,
		"max_memory":           server.MaxMemory,
		"max_players":          server.MaxPlayers,
		"priority":             server.Priority,
		"tags":                 nonNilSlice(server.Tags),
		"active":               server.Active,
		"workflows.when.start": nonNilSlice(workflows.When.Start),
		"workflows.when.stop":  nonNilSlice(workflows.When.Stop),
		"workflows.manual":     nonNilSlice(workflows.Manual),
		"source.type":          server.SourceType,
	}
	if server.ServerhostID.Valid {
		values["serverhost_id"] = server.ServerhostID.String()
	}
	if server.BlueprintID.Valid {
		values["source.blueprint"] = server.BlueprintID.String()
	}
	if server.Image.Valid {
		values["source.image"] = server.Image.String
	}
	return values, nil
}

// recordPersistentServerWriteAuditEvent records a persistent server create,
// update, or delete; see persistentServerWriteAuditDraft. Only a failure to
// record the event returns an error.
func (s *HTTPNetworkScopedRequest) recordPersistentServerWriteAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	action audit.Action,
	before, after *db.PersistentServer,
) error {
	draft, unreadable := persistentServerWriteAuditDraft(action, before, after)
	noteUnreadableAuditValues(ctx, unreadable)
	return s.recordAuditEvent(ctx, queries, draft)
}
