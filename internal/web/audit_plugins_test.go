package web

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"testing"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// auditTestSecretPluginSource is a plugin source that must never reach an
// audit event.
const auditTestSecretPluginSource = "https://deploy:plugin-source-token@plugins.example.com/luckperms.jar"

var auditPluginsTestActor = audit.Actor{Type: audit.ActorUser, ID: "user-1"}

var snakeCaseAuditPath = regexp.MustCompile(`^[a-z_]+(\.[a-z_]+)*$`)

// requireAuditFieldSpec checks that spec names exactly the keys of values,
// in snake_case, and redacts the names in redacted.
func requireAuditFieldSpec(t *testing.T, spec audit.FieldSpec, values audit.Fields, redacted ...string) {
	t.Helper()
	require.Equal(t, slices.Sorted(maps.Keys(spec)), slices.Sorted(maps.Keys(values)),
		"every mapped value needs a policy, and every policy a value")
	for name, policy := range spec {
		require.Regexp(t, snakeCaseAuditPath, name)
		if slices.Contains(redacted, name) {
			require.Equal(t, audit.Redact, policy, "%s must be redacted", name)
		} else {
			require.Equal(t, audit.Record, policy, "%s is recorded", name)
		}
	}
}

func auditTestPlugin(t *testing.T) db.Plugin {
	t.Helper()
	return db.Plugin{
		ID:          mustScanUUID(t, pluginTestPluginID),
		McNetworkID: mustScanUUID(t, auditTestNetworkID),
		Name:        "LuckPerms",
		SourceType:  "URL",
		SourceValue: auditTestSecretPluginSource,
	}
}

func TestPluginAuditValuesMapsAPIFields(t *testing.T) {
	values := pluginAuditValues(auditTestPlugin(t))

	require.Equal(t, audit.Fields{
		"name":         "LuckPerms",
		"source_type":  "URL",
		"source_value": auditTestSecretPluginSource,
	}, values)
	requireAuditFieldSpec(t, pluginAuditFields, values, "source_value")
}

func TestPluginWriteAuditDraft(t *testing.T) {
	before := auditTestPlugin(t)
	after := before
	after.Name = "LuckPerms-Legacy"
	after.SourceValue = "rotated-" + auditTestSecretPluginSource

	for _, test := range []struct {
		name          string
		action        audit.Action
		before, after *db.Plugin
		wantAction    audit.Action
		wantName      string
		wantChanges   string
	}{
		{
			name: "update records changed fields", action: audit.ActionPluginsUpdate, before: &before, after: &after,
			wantAction: "plugins.update", wantName: "LuckPerms-Legacy",
			wantChanges: `{"name": {"from": "LuckPerms", "to": "LuckPerms-Legacy"}, "source_value": {"changed": true}}`,
		},
		{
			name: "unchanged update records no changes", action: audit.ActionPluginsUpdate, before: &before, after: &before,
			wantAction: "plugins.update", wantName: "LuckPerms",
		},
		{
			name: "create records the new values", action: audit.ActionPluginsCreate, after: &before,
			wantAction: "plugins.create", wantName: "LuckPerms",
			wantChanges: `{"name": {"from": null, "to": "LuckPerms"}, "source_type": {"from": null, "to": "URL"}, "source_value": {"changed": true}}`,
		},
		{
			name: "delete records the old values", action: audit.ActionPluginsDelete, before: &before,
			wantAction: "plugins.delete", wantName: "LuckPerms",
			wantChanges: `{"name": {"from": "LuckPerms", "to": null}, "source_type": {"from": "URL", "to": null}, "source_value": {"changed": true}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			event, err := audit.NewEvent(auditPluginsTestActor, pluginWriteAuditDraft(test.action, test.before, test.after))

			require.NoError(t, err)
			require.Equal(t, test.wantAction, event.Action)
			require.Equal(t, audit.Resource{ID: pluginTestPluginID, Name: test.wantName}, event.Resource)
			if test.wantChanges == "" {
				require.Nil(t, event.Changes)
			} else {
				require.JSONEq(t, test.wantChanges, string(event.Changes))
			}
			require.NotContains(t, string(event.Changes), "plugin-source-token")
		})
	}
}

func auditTestPluginCollection(t *testing.T) db.PluginCollection {
	t.Helper()
	return db.PluginCollection{ID: mustScanUUID(t, pluginTestCollectionID), McNetworkID: mustScanUUID(t, auditTestNetworkID), Name: "essentials"}
}

func TestPluginCollectionWriteAuditDraftRecordsNoChangesForAnUnchangedUpdate(t *testing.T) {
	collection := auditTestPluginCollection(t)
	draft := pluginCollectionWriteAuditDraft(audit.ActionPluginsUpdateCollection, &collection, &collection)

	event, err := audit.NewEvent(auditPluginsTestActor, draft)

	require.NoError(t, err)
	require.Equal(t, audit.Action("plugins.update_collection"), event.Action)
	require.Equal(t, audit.Resource{ID: pluginTestCollectionID, Name: "essentials"}, event.Resource)
	require.Nil(t, event.Changes)
}

func auditTestCollectionMember(t *testing.T) db.PluginCollectionPlugin {
	t.Helper()
	return db.PluginCollectionPlugin{
		ID:                 mustScanUUID(t, pluginTestMemberID),
		McNetworkID:        mustScanUUID(t, auditTestNetworkID),
		PluginCollectionID: mustScanUUID(t, pluginTestCollectionID),
		PluginID:           mustScanUUID(t, pluginTestPluginID),
		Version:            pgtype.Text{String: "5.4", Valid: true},
		Required:           true,
	}
}

func TestPluginCollectionMemberAuditDraftRecordsARemovedMemberWithoutAVersion(t *testing.T) {
	collection := auditTestPluginCollection(t)
	member := auditTestCollectionMember(t)
	member.Version = pgtype.Text{}
	wantChanges := `{
		"plugin_collection_plugin_id": {"from": "` + pluginTestMemberID + `", "to": null},
		"plugin_id": {"from": "` + pluginTestPluginID + `", "to": null},
		"plugin_name": {"from": "LuckPerms", "to": null},
		"required": {"from": true, "to": null}
	}`
	draft := pluginCollectionMemberAuditDraft(audit.ActionPluginsRemoveCollectionPlugin, collection, member, "LuckPerms")

	event, err := audit.NewEvent(auditPluginsTestActor, draft)

	require.NoError(t, err)
	require.Equal(t, audit.Action("plugins.remove_collection_plugin"), event.Action)
	require.Equal(t, audit.Resource{ID: pluginTestCollectionID, Name: "essentials"}, event.Resource)
	require.JSONEq(t, wantChanges, string(event.Changes))
}

func TestPluginCollectionMemberAuditFieldsCoverEveryValue(t *testing.T) {
	draft := pluginCollectionMemberAuditDraft(audit.ActionPluginsAddCollectionPlugin, auditTestPluginCollection(t), auditTestCollectionMember(t), "LuckPerms")

	requireAuditFieldSpec(t, pluginCollectionMemberAuditFields, draft.After)
}

const (
	pluginTestAssignmentID    = "00000000-0000-0000-0000-0000000000c4"
	pluginTestPersistentID    = "00000000-0000-0000-0000-0000000000c5"
	pluginTestOtherPluginID   = "00000000-0000-0000-0000-0000000000c6"
	pluginTestSecondGroupID   = "00000000-0000-0000-0000-0000000000c7"
	pluginTestAssignmentTwoID = "00000000-0000-0000-0000-0000000000c8"
)

// auditTestPluginAssignment assigns the test plugin to the test server group.
func auditTestPluginAssignment(t *testing.T) db.PluginAssignment {
	t.Helper()
	return db.PluginAssignment{
		ID:            mustScanUUID(t, pluginTestAssignmentID),
		McNetworkID:   mustScanUUID(t, auditTestNetworkID),
		PluginID:      mustScanUUID(t, pluginTestPluginID),
		ServerGroupID: mustScanUUID(t, auditTestGroupID),
		Version:       pgtype.Text{String: "5.4", Valid: true},
		Required:      true,
	}
}

func TestPluginAssignmentAuditValuesMapsAPIFields(t *testing.T) {
	groupAssignment := auditTestPluginAssignment(t)
	persistentAssignment := groupAssignment
	persistentAssignment.ServerGroupID = pgtype.UUID{}
	persistentAssignment.PersistentServerID = mustScanUUID(t, pluginTestPersistentID)
	persistentAssignment.Version = pgtype.Text{}

	version := "5.4"
	require.Equal(t, audit.Fields{
		"plugin_id":       pluginTestPluginID,
		"version":         &version,
		"required":        true,
		"server_group_id": auditTestGroupID,
	}, pluginAssignmentAuditValues(groupAssignment))
	require.Equal(t, audit.Fields{
		"plugin_id":            pluginTestPluginID,
		"version":              (*string)(nil),
		"required":             true,
		"persistent_server_id": pluginTestPersistentID,
	}, pluginAssignmentAuditValues(persistentAssignment))

	values := pluginAssignmentAuditValues(groupAssignment)
	values["persistent_server_id"] = pluginTestPersistentID
	requireAuditFieldSpec(t, pluginAssignmentAuditFields, values)
}

func TestPluginAssignmentWriteAuditDraft(t *testing.T) {
	before := auditTestPluginAssignment(t)
	after := before
	after.PluginID = mustScanUUID(t, pluginTestOtherPluginID)
	after.Version = pgtype.Text{}

	for _, test := range []struct {
		name          string
		action        audit.Action
		before, after *db.PluginAssignment
		wantAction    audit.Action
		wantChanges   string
	}{
		{
			name: "update", action: audit.ActionPluginAssignmentsUpdate, before: &before, after: &after, wantAction: "plugin_assignments.update",
			wantChanges: `{"plugin_id": {"from": "` + pluginTestPluginID + `", "to": "` + pluginTestOtherPluginID + `"}, "version": {"from": "5.4", "to": null}}`,
		},
		{name: "unchanged update", action: audit.ActionPluginAssignmentsUpdate, before: &before, after: &before, wantAction: "plugin_assignments.update"},
	} {
		t.Run(test.name, func(t *testing.T) {
			event, err := audit.NewEvent(auditPluginsTestActor, pluginAssignmentWriteAuditDraft(test.action, test.before, test.after, "LuckPerms"))

			require.NoError(t, err)
			require.Equal(t, test.wantAction, event.Action)
			require.Equal(t, audit.Resource{ID: pluginTestAssignmentID, Name: "LuckPerms"}, event.Resource)
			if test.wantChanges == "" {
				require.Nil(t, event.Changes)
			} else {
				require.JSONEq(t, test.wantChanges, string(event.Changes))
			}
		})
	}
}

const pluginTestCollectionAssignmentID = "00000000-0000-0000-0000-0000000000c9"

func auditTestCollectionAssignment(t *testing.T) db.PluginCollectionAssignment {
	t.Helper()
	return db.PluginCollectionAssignment{
		ID:                 mustScanUUID(t, pluginTestCollectionAssignmentID),
		McNetworkID:        mustScanUUID(t, auditTestNetworkID),
		PluginCollectionID: mustScanUUID(t, pluginTestCollectionID),
		ServerGroupID:      mustScanUUID(t, auditTestGroupID),
	}
}

func TestPluginCollectionAssignmentAuditDraft(t *testing.T) {
	assignment := auditTestCollectionAssignment(t)
	for _, test := range []struct {
		action      audit.Action
		wantAction  audit.Action
		wantChanges string
	}{
		{action: audit.ActionPluginAssignmentsInstallCollection, wantAction: "plugin_assignments.install_collection",
			wantChanges: `{"plugin_collection_id": {"from": null, "to": "` + pluginTestCollectionID + `"}, "server_group_id": {"from": null, "to": "` + auditTestGroupID + `"}}`},
		{action: audit.ActionPluginAssignmentsUninstallCollection, wantAction: "plugin_assignments.uninstall_collection",
			wantChanges: `{"plugin_collection_id": {"from": "` + pluginTestCollectionID + `", "to": null}, "server_group_id": {"from": "` + auditTestGroupID + `", "to": null}}`},
		{action: audit.ActionPluginAssignmentsReapplyCollection, wantAction: "plugin_assignments.reapply_collection"},
	} {
		t.Run(string(test.action), func(t *testing.T) {
			event, err := audit.NewEvent(auditPluginsTestActor, pluginCollectionAssignmentAuditDraft(test.action, assignment, "essentials"))

			require.NoError(t, err)
			require.Equal(t, test.wantAction, event.Action)
			require.Equal(t, audit.Resource{ID: pluginTestCollectionAssignmentID, Name: "essentials"}, event.Resource)
			if test.wantChanges == "" {
				require.Nil(t, event.Changes)
			} else {
				require.JSONEq(t, test.wantChanges, string(event.Changes))
			}
		})
	}
}

func TestPluginCollectionAssignmentAuditFieldsCoverEveryValue(t *testing.T) {
	assignment := auditTestCollectionAssignment(t)
	assignment.PersistentServerID = mustScanUUID(t, pluginTestPersistentID)

	draft := pluginCollectionAssignmentAuditDraft(audit.ActionPluginAssignmentsInstallCollection, assignment, "essentials")

	requireAuditFieldSpec(t, pluginCollectionAssignmentAuditFields, draft.After)
}

func TestCollectionAssignmentFromRef(t *testing.T) {
	groupRef := pluginCollectionAssignmentRef{
		id:                 mustScanUUID(t, pluginTestCollectionAssignmentID),
		pluginCollectionID: mustScanUUID(t, pluginTestCollectionID),
		target:             serverGroupPluginTarget(mustScanUUID(t, auditTestGroupID)),
	}
	persistentRef := groupRef
	persistentRef.target = persistentServerPluginTarget(mustScanUUID(t, pluginTestPersistentID))

	wantGroup := auditTestCollectionAssignment(t)
	wantGroup.McNetworkID = pgtype.UUID{}
	require.Equal(t, wantGroup, collectionAssignmentFromRef(groupRef))
	wantPersistent := wantGroup
	wantPersistent.ServerGroupID = pgtype.UUID{}
	wantPersistent.PersistentServerID = mustScanUUID(t, pluginTestPersistentID)
	require.Equal(t, wantPersistent, collectionAssignmentFromRef(persistentRef))
}

// decodeAuditChanges decodes an event's changes by field name.
func decodeAuditChanges(t *testing.T, changes []byte) map[string]json.RawMessage {
	t.Helper()
	var decoded map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(changes, &decoded))
	return decoded
}
