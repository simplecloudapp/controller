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

// serverGroupAuditFields is what server group create, update, and delete
// events record. Fields inside the API's nested objects use dotted paths of
// their JSON names, for example "scaling.max_servers". Plugins attached on
// create are not recorded, and neither are properties: they change too often.
var serverGroupAuditFields = audit.FieldSpec{
	"name":                              audit.Record,
	"type":                              audit.Record,
	"min_memory":                        audit.Record,
	"max_memory":                        audit.Record,
	"max_players":                       audit.Record,
	"priority":                          audit.Record,
	"tags":                              audit.Record,
	"active":                            audit.Record,
	"deployment.strategy":               audit.Record,
	"deployment.hosts":                  audit.Record,
	"scaling.min_servers":               audit.Record,
	"scaling.max_servers":               audit.Record,
	"scaling.scaling_mode":              audit.Record,
	"scaling.available_slots":           audit.Record,
	"scaling.player_threshold":          audit.Record,
	"scaling.scale_down.idle_time":      audit.Record,
	"scaling.scale_down.ignore_players": audit.Record,
	"workflows.when.start":              audit.Record,
	"workflows.when.stop":               audit.Record,
	"workflows.manual":                  audit.Record,
	"source.type":                       audit.Record,
	"source.blueprint":                  audit.Record,
	// An image reference may embed registry credentials.
	"source.image": audit.Redact,
}

// serverGroupWriteAuditDraft describes a create (before is nil), update, or
// delete (after is nil) of a server group; at least one must be set. The
// resource name is the group's name after the write, or before it on delete.
//
// Unreadable values never block the write; see writeAuditDraft.
func serverGroupWriteAuditDraft(action audit.Action, before, after *db.ServerGroup) (draft audit.Draft, unreadable error) {
	return writeAuditDraft(action, serverGroupAuditFields,
		before, after, serverGroupAuditResource, serverGroupAuditValues)
}

// serverGroupActionAuditDraft describes an execute action on a server group
// that records no parameters.
func serverGroupActionAuditDraft(action audit.Action, group db.ServerGroup) audit.Draft {
	return audit.Draft{
		Action:   action,
		Resource: serverGroupAuditResource(group),
	}
}

// serverGroupWorkflowAuditDraft describes a manual workflow run on a server
// group. The workflow ID is recorded as changing from null.
func serverGroupWorkflowAuditDraft(group db.ServerGroup, workflowID string) audit.Draft {
	draft := serverGroupActionAuditDraft(audit.ActionServerGroupsRunWorkflow, group)
	draft.After = audit.Fields{"workflow_id": workflowID}
	draft.Fields = workflowAuditFields
	return draft
}

func serverGroupAuditResource(group db.ServerGroup) audit.Resource {
	return audit.Resource{ID: group.ID.String(), Name: group.Name}
}

// serverGroupAuditValues returns a stored server group's values keyed by the
// names in serverGroupAuditFields, decoded the way the API returns them.
// Absent optional values are left out, so they compare as null.
func serverGroupAuditValues(group db.ServerGroup) (audit.Fields, error) {
	// Decode errors are fixed messages without the cause: json.Unmarshal
	// errors can quote stored values, for example a whole overflowing number.
	var deployment models.DeploymentConfig
	if json.Unmarshal(group.DeploymentConfig, &deployment) != nil {
		return nil, errors.New("server group deployment config is unreadable")
	}
	var scaling models.ScalingConfig
	if json.Unmarshal(group.ScalingConfig, &scaling) != nil {
		return nil, errors.New("server group scaling config is unreadable")
	}
	var workflows models.WorkflowsConfig
	if json.Unmarshal(group.WorkflowsConfig, &workflows) != nil {
		return nil, errors.New("server group workflows config is unreadable")
	}

	values := audit.Fields{
		"name":                              group.Name,
		"type":                              group.Type,
		"min_memory":                        group.MinMemory,
		"max_memory":                        group.MaxMemory,
		"max_players":                       group.MaxPlayers,
		"priority":                          group.Priority,
		"tags":                              nonNilSlice(group.Tags),
		"active":                            group.Active,
		"deployment.strategy":               deployment.Strategy,
		"deployment.hosts":                  nonNilSlice(deployment.Hosts),
		"scaling.min_servers":               scaling.MinServers,
		"scaling.max_servers":               scaling.MaxServers,
		"scaling.scaling_mode":              scaling.ScalingMode,
		"scaling.available_slots":           scaling.AvailableSlots,
		"scaling.player_threshold":          scaling.PlayerThreshold,
		"scaling.scale_down.idle_time":      scaling.ScaleDown.IdleTime,
		"scaling.scale_down.ignore_players": scaling.ScaleDown.IgnorePlayers,
		"workflows.when.start":              nonNilSlice(workflows.When.Start),
		"workflows.when.stop":               nonNilSlice(workflows.When.Stop),
		"workflows.manual":                  nonNilSlice(workflows.Manual),
		"source.type":                       group.SourceType,
	}
	if group.BlueprintID.Valid {
		values["source.blueprint"] = group.BlueprintID.String()
	}
	if group.Image.Valid {
		values["source.image"] = group.Image.String
	}
	return values, nil
}

// recordServerGroupWriteAuditEvent records a server group create, update, or
// delete; see serverGroupWriteAuditDraft. Only a failure to record the event
// returns an error.
func (s *HTTPNetworkScopedRequest) recordServerGroupWriteAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	action audit.Action,
	before, after *db.ServerGroup,
) error {
	draft, unreadable := serverGroupWriteAuditDraft(action, before, after)
	noteUnreadableAuditValues(ctx, unreadable)
	return s.recordAuditEvent(ctx, queries, draft)
}
