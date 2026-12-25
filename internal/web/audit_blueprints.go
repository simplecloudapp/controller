package web

import (
	"context"
	"encoding/json"
	"errors"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
)

// errBlueprintRuntimeConfigUnreadable reports a stored runtime config that
// does not decode. It never carries the decode error, which can quote the
// stored JSON.
var errBlueprintRuntimeConfigUnreadable = errors.New("blueprint runtime config is unreadable")

// blueprintAuditFields is what blueprint create, update, and delete events
// record.
var blueprintAuditFields = audit.FieldSpec{
	"name":              audit.Record,
	"configurator":      audit.Record,
	"minecraft_version": audit.Record,
	// A server URL may embed credentials.
	"server_url":          audit.Redact,
	"server_software":     audit.Record,
	"software_version":    audit.Record,
	"runtime_config.type": audit.Record,
	// Runtime options are free-form and may hold secrets.
	"runtime_config.with": audit.Redact,
	"workflow_steps":      audit.Record,
}

// blueprintWriteAuditDraft describes a create (before is nil), update, or
// delete (after is nil) of a blueprint; at least one must be set. The
// resource name is the blueprint's name after the write, or before it on
// delete.
//
// Unreadable values never block the write; see writeAuditDraft.
func blueprintWriteAuditDraft(action audit.Action, before, after *db.Blueprint) (draft audit.Draft, unreadable error) {
	return writeAuditDraft(action, blueprintAuditFields,
		before, after, blueprintAuditResource, blueprintAuditValues)
}

func blueprintAuditResource(blueprint db.Blueprint) audit.Resource {
	return audit.Resource{ID: blueprint.ID.String(), Name: blueprint.Name}
}

// blueprintAuditValues returns a stored blueprint's values keyed by the
// names in blueprintAuditFields, decoded the way the API returns them.
func blueprintAuditValues(blueprint db.Blueprint) (audit.Fields, error) {
	var runtimeConfig struct {
		Type string          `json:"type"`
		With json.RawMessage `json:"with"`
	}
	if err := json.Unmarshal(blueprint.RuntimeConfig, &runtimeConfig); err != nil {
		return nil, errBlueprintRuntimeConfigUnreadable
	}
	with, err := decodeAuditObject(runtimeConfig.With)
	if err != nil {
		return nil, errBlueprintRuntimeConfigUnreadable
	}
	return audit.Fields{
		"name":                blueprint.Name,
		"configurator":        blueprint.Configurator,
		"minecraft_version":   blueprint.MinecraftVersion,
		"server_url":          blueprint.ServerUrl,
		"server_software":     blueprint.ServerSoftware,
		"software_version":    blueprint.SoftwareVersion,
		"runtime_config.type": runtimeConfig.Type,
		"runtime_config.with": with,
		"workflow_steps":      nonNilSlice(blueprint.WorkflowSteps),
	}, nil
}

// recordBlueprintWriteAuditEvent records a blueprint create, update, or
// delete; see blueprintWriteAuditDraft. Only a failure to record the event
// returns an error.
func (s *HTTPNetworkScopedRequest) recordBlueprintWriteAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	action audit.Action,
	before, after *db.Blueprint,
) error {
	draft, unreadable := blueprintWriteAuditDraft(action, before, after)
	noteUnreadableAuditValues(ctx, unreadable)
	return s.recordAuditEvent(ctx, queries, draft)
}
