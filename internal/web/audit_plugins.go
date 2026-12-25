package web

import (
	"context"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/models"
	"controller-v2/internal/pgutil"

	"github.com/jackc/pgx/v5/pgtype"
)

// pluginAuditFields is what plugin create, update, and delete events record.
var pluginAuditFields = audit.FieldSpec{
	"name":        audit.Record,
	"source_type": audit.Record,
	// A URL source may carry an access token.
	"source_value": audit.Redact,
}

// pluginCollectionAuditFields is what plugin collection create, update, and
// delete events record.
var pluginCollectionAuditFields = audit.FieldSpec{
	"name": audit.Record,
}

// pluginCollectionMemberAuditFields is what adding a plugin to a collection
// or removing it records. The membership ID uses the name the DELETE endpoint
// takes it by.
var pluginCollectionMemberAuditFields = audit.FieldSpec{
	"plugin_collection_plugin_id": audit.Record,
	"plugin_id":                   audit.Record,
	"plugin_name":                 audit.Record,
	"version":                     audit.Record,
	"required":                    audit.Record,
}

// pluginWriteAuditDraft describes a create (before is nil), update, or delete
// (after is nil) of a plugin; at least one must be set. The resource name is
// the plugin's name after the write, or before it on delete.
func pluginWriteAuditDraft(action audit.Action, before, after *db.Plugin) audit.Draft {
	draft := audit.Draft{
		Action: action,
		Fields: pluginAuditFields,
	}
	if before != nil {
		draft.Resource = pluginAuditResource(*before)
		draft.Before = pluginAuditValues(*before)
	}
	if after != nil {
		draft.Resource = pluginAuditResource(*after)
		draft.After = pluginAuditValues(*after)
	}
	return draft
}

func pluginAuditResource(plugin db.Plugin) audit.Resource {
	return audit.Resource{ID: plugin.ID.String(), Name: plugin.Name}
}

// pluginAuditValues returns a stored plugin's values keyed by the names in
// pluginAuditFields.
func pluginAuditValues(plugin db.Plugin) audit.Fields {
	return audit.Fields{
		"name":         plugin.Name,
		"source_type":  plugin.SourceType,
		"source_value": plugin.SourceValue,
	}
}

// recordPluginWriteAuditEvent records a plugin create, update, or delete; see
// pluginWriteAuditDraft.
func (s *HTTPNetworkScopedRequest) recordPluginWriteAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	action audit.Action,
	before, after *db.Plugin,
) error {
	return s.recordAuditEvent(ctx, queries, pluginWriteAuditDraft(action, before, after))
}

// pluginCollectionWriteAuditDraft describes a create (before is nil), update,
// or delete (after is nil) of a plugin collection; at least one must be set.
func pluginCollectionWriteAuditDraft(action audit.Action, before, after *db.PluginCollection) audit.Draft {
	draft := audit.Draft{
		Action: action,
		Fields: pluginCollectionAuditFields,
	}
	if before != nil {
		draft.Resource = pluginCollectionAuditResource(*before)
		draft.Before = audit.Fields{"name": before.Name}
	}
	if after != nil {
		draft.Resource = pluginCollectionAuditResource(*after)
		draft.After = audit.Fields{"name": after.Name}
	}
	return draft
}

// pluginCollectionAuditResource identifies a collection. Collections share
// the plugins resource type; their actions tell them apart from plugins.
func pluginCollectionAuditResource(collection db.PluginCollection) audit.Resource {
	return audit.Resource{ID: collection.ID.String(), Name: collection.Name}
}

// recordPluginCollectionWriteAuditEvent records a plugin collection create,
// update, or delete; see pluginCollectionWriteAuditDraft.
func (s *HTTPNetworkScopedRequest) recordPluginCollectionWriteAuditEvent(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	action audit.Action,
	before, after *db.PluginCollection,
) error {
	return s.recordAuditEvent(ctx, queries, pluginCollectionWriteAuditDraft(action, before, after))
}

// pluginCollectionMemberAuditDraft describes adding a plugin to a collection
// (audit.ActionPluginsAddCollectionPlugin) or removing it. The resource is
// the collection, so its history shows its membership changes.
func pluginCollectionMemberAuditDraft(
	action audit.Action,
	collection db.PluginCollection,
	member db.PluginCollectionPlugin,
	pluginName string,
) audit.Draft {
	draft := audit.Draft{
		Action:   action,
		Resource: pluginCollectionAuditResource(collection),
		Fields:   pluginCollectionMemberAuditFields,
	}
	values := audit.Fields{
		"plugin_collection_plugin_id": member.ID.String(),
		"plugin_id":                   member.PluginID.String(),
		"plugin_name":                 pluginName,
		"version":                     pgutil.TextPtr(member.Version),
		"required":                    member.Required,
	}
	if action == audit.ActionPluginsAddCollectionPlugin {
		draft.After = values
	} else {
		draft.Before = values
	}
	return draft
}

// pluginAssignmentAuditFields is what plugin assignment create, update, and
// delete events record. Exactly one target ID is set.
var pluginAssignmentAuditFields = audit.FieldSpec{
	"plugin_id":            audit.Record,
	"version":              audit.Record,
	"required":             audit.Record,
	"server_group_id":      audit.Record,
	"persistent_server_id": audit.Record,
}

// pluginAssignmentWriteAuditDraft describes a create (before is nil), update,
// or delete (after is nil) of a plugin assignment; at least one must be set.
// The resource name is the assigned plugin's name, after the write if there
// is an after.
func pluginAssignmentWriteAuditDraft(action audit.Action, before, after *db.PluginAssignment, pluginName string) audit.Draft {
	draft := audit.Draft{
		Action: action,
		Fields: pluginAssignmentAuditFields,
	}
	if before != nil {
		draft.Resource = pluginAssignmentAuditResource(*before, pluginName)
		draft.Before = pluginAssignmentAuditValues(*before)
	}
	if after != nil {
		draft.Resource = pluginAssignmentAuditResource(*after, pluginName)
		draft.After = pluginAssignmentAuditValues(*after)
	}
	return draft
}

func pluginAssignmentAuditResource(assignment db.PluginAssignment, pluginName string) audit.Resource {
	return audit.Resource{ID: assignment.ID.String(), Name: pluginName}
}

// pluginAssignmentAuditValues returns a stored assignment's values keyed by
// the names in pluginAssignmentAuditFields. The unset target is left out.
func pluginAssignmentAuditValues(assignment db.PluginAssignment) audit.Fields {
	values := audit.Fields{
		"plugin_id": assignment.PluginID.String(),
		"version":   pgutil.TextPtr(assignment.Version),
		"required":  assignment.Required,
	}
	if assignment.ServerGroupID.Valid {
		values["server_group_id"] = assignment.ServerGroupID.String()
	}
	if assignment.PersistentServerID.Valid {
		values["persistent_server_id"] = assignment.PersistentServerID.String()
	}
	return values
}

// pluginInstallationAuditDrafts describes what an installation created:
// plugins.create for each plugin created by its details,
// plugin_assignments.install_collection for each collection installed, then
// plugin_assignments.create for each assignment. Rows that already existed
// are left out.
func pluginInstallationAuditDrafts(counts pluginInstallationCounts) []audit.Draft {
	drafts := make([]audit.Draft, 0,
		len(counts.createdPlugins)+len(counts.createdCollectionAssignments)+len(counts.createdAssignments))
	for i := range counts.createdPlugins {
		drafts = append(drafts, pluginWriteAuditDraft(audit.ActionPluginsCreate, nil, &counts.createdPlugins[i]))
	}
	for _, installed := range counts.createdCollectionAssignments {
		drafts = append(drafts, pluginCollectionAssignmentAuditDraft(audit.ActionPluginAssignmentsInstallCollection, installed.assignment, installed.collectionName))
	}
	for _, created := range counts.createdAssignments {
		drafts = append(drafts, pluginAssignmentWriteAuditDraft(audit.ActionPluginAssignmentsCreate, nil, &created.assignment, created.pluginName))
	}
	return drafts
}

// recordPluginInstallationAuditEvents records what an installation created
// with one insert; see pluginInstallationAuditDrafts.
func (s *HTTPNetworkScopedRequest) recordPluginInstallationAuditEvents(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	counts pluginInstallationCounts,
) error {
	return s.recordAuditEvents(ctx, queries, pluginInstallationAuditDrafts(counts))
}

// recordDeletedPluginAssignmentsAuditEvents records plugin_assignments.delete
// for each deleted assignment, named after its plugin, with one insert. Its
// error matches errAuditRecordFailed.
func (s *HTTPNetworkScopedRequest) recordDeletedPluginAssignmentsAuditEvents(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	deleted []db.PluginAssignment,
) error {
	pluginNames := make(map[pgtype.UUID]string)
	drafts := make([]audit.Draft, 0, len(deleted))
	for i := range deleted {
		name, known := pluginNames[deleted[i].PluginID]
		if !known {
			plugin, err := queries.GetPlugin(ctx, deleted[i].PluginID)
			if err != nil {
				return auditRecordFailure("record audit event: look up plugin name", err)
			}
			name = plugin.Name
			pluginNames[deleted[i].PluginID] = name
		}
		drafts = append(drafts, pluginAssignmentWriteAuditDraft(audit.ActionPluginAssignmentsDelete, &deleted[i], nil, name))
	}
	return s.recordAuditEvents(ctx, queries, drafts)
}

// pluginCollectionAssignmentAuditFields is what installing and uninstalling a
// collection records. Exactly one target ID is set.
var pluginCollectionAssignmentAuditFields = audit.FieldSpec{
	"plugin_collection_id": audit.Record,
	"server_group_id":      audit.Record,
	"persistent_server_id": audit.Record,
}

// pluginCollectionAssignmentAuditDraft describes installing a collection on a
// target (audit.ActionPluginAssignmentsInstallCollection), uninstalling it,
// or reapplying it where that added plugin assignments. Reapplying changes
// nothing on the collection assignment, so it records no changes; the plugin
// assignments it creates record their own events.
func pluginCollectionAssignmentAuditDraft(action audit.Action, assignment db.PluginCollectionAssignment, collectionName string) audit.Draft {
	draft := audit.Draft{
		Action:   action,
		Resource: audit.Resource{ID: assignment.ID.String(), Name: collectionName},
	}
	values := audit.Fields{"plugin_collection_id": assignment.PluginCollectionID.String()}
	if assignment.ServerGroupID.Valid {
		values["server_group_id"] = assignment.ServerGroupID.String()
	}
	if assignment.PersistentServerID.Valid {
		values["persistent_server_id"] = assignment.PersistentServerID.String()
	}
	switch action {
	case audit.ActionPluginAssignmentsInstallCollection:
		draft.Fields, draft.After = pluginCollectionAssignmentAuditFields, values
	case audit.ActionPluginAssignmentsUninstallCollection:
		draft.Fields, draft.Before = pluginCollectionAssignmentAuditFields, values
	default:
		// Reapplying records no changes.
	}
	return draft
}

// collectionAssignmentFromRef returns the stored collection assignment ref
// describes.
func collectionAssignmentFromRef(ref pluginCollectionAssignmentRef) db.PluginCollectionAssignment {
	assignment := db.PluginCollectionAssignment{ID: ref.id, PluginCollectionID: ref.pluginCollectionID}
	if ref.target.targetType == pluginTargetTypeServerGroup {
		assignment.ServerGroupID = ref.target.id
	} else {
		assignment.PersistentServerID = ref.target.id
	}
	return assignment
}

// recordCollectionInstallationAuditEvents records installing a collection
// with one insert: install_collection for each collection assignment
// created, then what materializing it created; see
// pluginInstallationAuditDrafts.
func (s *HTTPNetworkScopedRequest) recordCollectionInstallationAuditEvents(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	collectionName string,
	created []db.PluginCollectionAssignment,
	plugins pluginInstallationCounts,
) error {
	drafts := make([]audit.Draft, 0, len(created))
	for _, assignment := range created {
		drafts = append(drafts, pluginCollectionAssignmentAuditDraft(audit.ActionPluginAssignmentsInstallCollection, assignment, collectionName))
	}
	return s.recordAuditEvents(ctx, queries, append(drafts, pluginInstallationAuditDrafts(plugins)...))
}

// installPluginsOnNewServerGroup installs a new server group's plugins and
// collections and records what that created; see
// recordPluginInstallationAuditEvents.
func (s *HTTPNetworkScopedRequest) installPluginsOnNewServerGroup(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	serverGroupID pgtype.UUID,
	inputs []models.PluginReferenceInput,
	pluginCollectionIDs []string,
) error {
	installed, err := s.installDirectPluginsBeforeCollectionsForServerGroup(ctx, queries, serverGroupID, inputs, pluginCollectionIDs)
	if err != nil {
		return err
	}
	return s.recordPluginInstallationAuditEvents(ctx, queries, installed)
}

// installPluginsOnNewPersistentServer installs a new persistent server's
// plugins and collections and records what that created; see
// recordPluginInstallationAuditEvents.
func (s *HTTPNetworkScopedRequest) installPluginsOnNewPersistentServer(
	ctx context.Context,
	queries dbscope.NetworkQueries,
	persistentServerID pgtype.UUID,
	inputs []models.PluginReferenceInput,
	pluginCollectionIDs []string,
) error {
	installed, err := s.installDirectPluginsBeforeCollectionsForPersistentServer(ctx, queries, persistentServerID, inputs, pluginCollectionIDs)
	if err != nil {
		return err
	}
	return s.recordPluginInstallationAuditEvents(ctx, queries, installed)
}
