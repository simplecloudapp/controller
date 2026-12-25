package web

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"testing"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// The persistent server and server group a conversion creates.
const (
	conversionAuditTargetServerID = "00000000-0000-0000-0000-0000000000f4"
	conversionAuditTargetGroupID  = "00000000-0000-0000-0000-0000000000f5"
)

// newConversionAuditDB returns a fake whose inactive group and persistent
// server can be converted.
func newConversionAuditDB(t *testing.T) *persistentServerHandlerDB {
	t.Helper()
	d := newPersistentServerHandlerDB(t)
	d.group = auditTestServerGroup(t)
	d.group.Active = false
	d.locked.Active = false
	d.written = d.locked
	d.written.ID = mustScanUUID(t, conversionAuditTargetServerID)
	d.writtenGroup = d.group
	d.writtenGroup.ID = mustScanUUID(t, conversionAuditTargetGroupID)
	return d
}

var conversionAuditCalls = map[string]persistentServerHandlerCall{
	"group to persistent": {
		handler: (*HTTPNetworkScopedRequest).handleConvertGroupToPersistent, method: http.MethodPost,
		query: "server_group_id=" + auditTestGroupID, body: `{"serverhost_id": "` + persistentTestServerhostID + `"}`,
	},
	"persistent to group": {
		handler: (*HTTPNetworkScopedRequest).handleConvertPersistentToGroup, method: http.MethodPost,
		query: persistentTestQuery, body: `{"deployment": {"hosts": []}, "scaling": ` + conversionScalingJSON + `}`,
	},
}

func fieldNamesWithout(spec audit.FieldSpec, absent ...string) []string {
	return slices.DeleteFunc(slices.Collect(maps.Keys(spec)), func(name string) bool { return slices.Contains(absent, name) })
}

func TestConversionAuditDraftsRecordTheSourceAndTargetID(t *testing.T) {
	group := auditTestServerGroup(t)
	server := persistentTestServer(t)
	for _, test := range []struct {
		name         string
		draft        func() (audit.Draft, error)
		wantAction   audit.Action
		wantResource audit.Resource
		wantLink     string
		wantFields   []string
	}{
		{
			name:         "group to persistent",
			draft:        func() (audit.Draft, error) { return serverGroupConversionAuditDraft(group, server) },
			wantAction:   "server_groups.convert_to_persistent",
			wantResource: audit.Resource{ID: auditTestGroupID, Name: "lobby"},
			wantLink:     `"persistent_server_id":{"from":null,"to":"` + persistentTestServerID + `"}`,
			wantFields:   fieldNamesWithout(serverGroupConvertAuditFields, "source.blueprint"),
		},
		{
			name:         "persistent to group",
			draft:        func() (audit.Draft, error) { return persistentServerConversionAuditDraft(server, group) },
			wantAction:   "persistent_servers.convert_to_group",
			wantResource: audit.Resource{ID: persistentTestServerID, Name: "survival"},
			wantLink:     `"server_group_id":{"from":null,"to":"` + auditTestGroupID + `"}`,
			wantFields:   fieldNamesWithout(persistentServerConvertAuditFields, "source.blueprint"),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			draft, unreadable := test.draft()
			require.NoError(t, unreadable)

			event, err := audit.NewEvent(persistentTestActor, draft)

			require.NoError(t, err)
			require.Equal(t, test.wantAction, event.Action)
			require.Equal(t, test.wantResource, event.Resource)
			require.Contains(t, string(event.Changes), test.wantLink)
			require.Contains(t, string(event.Changes), `"max_players":{"from":20,"to":null}`, "the source is recorded like a delete")
			requirePersistentAuditChangedFields(t, event.Changes, test.wantFields)
			require.NotContains(t, string(event.Changes), `"properties"`)
			require.Contains(t, string(event.Changes), `"source.image":{"changed":true}`)
			require.NotContains(t, string(event.Changes), auditTestSecretProperty)
			require.NotContains(t, string(event.Changes), "registry-password")
		})
	}
}

func TestPersistentServerConversionAuditDraftSurvivesAnUnreadableSource(t *testing.T) {
	draft, unreadable := persistentServerConversionAuditDraft(corruptPersistentServer(t), auditTestServerGroup(t))

	require.EqualError(t, unreadable, "audit before values are unreadable: persistent server workflows config is unreadable")
	event, err := audit.NewEvent(persistentTestActor, draft)
	require.NoError(t, err, "the draft is still recordable")
	require.JSONEq(t, `{"server_group_id": {"from": null, "to": "`+auditTestGroupID+`"}}`, string(event.Changes))
}

func TestConversionHandlersRecordSourceAndTargetEvents(t *testing.T) {
	for _, test := range []struct {
		name       string
		wantLog    []string
		wantSource db.InsertAuditEventParams
		wantTarget db.InsertAuditEventParams
		wantLink   string
	}{
		{
			name: "group to persistent",
			wantLog: []string{
				"Begin", "GetServerGroupForConversion", "GetGroupConversionBlockers", "GetPersistentServerByName",
				"CreatePersistentServer", "MoveGroupToPersistentPlugins", "MoveGroupToPersistentCollections",
				"DeleteServerGroupByNetwork", "InsertAuditEvent", "InsertAuditEvent", "Commit",
			},
			wantSource: db.InsertAuditEventParams{Action: "server_groups.convert_to_persistent", ResourceType: "server_groups", ResourceID: auditTestGroupID,
				ResourceName: pgtype.Text{String: "lobby", Valid: true}},
			wantTarget: db.InsertAuditEventParams{Action: "persistent_servers.create", ResourceType: "persistent_servers", ResourceID: conversionAuditTargetServerID,
				ResourceName: pgtype.Text{String: "survival", Valid: true}},
			wantLink: `{"from": null, "to": "` + conversionAuditTargetServerID + `"}`,
		},
		{
			name: "persistent to group",
			wantLog: []string{
				"Begin", "GetPersistentServerByUniqueIdAndNetworkForUpdate", "HasPersistentConversionServers", "GetServerGroupByNetworkAndName",
				"CreateServerGroup", "MovePersistentToGroupPlugins", "MovePersistentToGroupCollections",
				"DeletePersistentServerByNetwork", "InsertAuditEvent", "InsertAuditEvent", "Commit",
			},
			wantSource: db.InsertAuditEventParams{Action: "persistent_servers.convert_to_group", ResourceType: "persistent_servers", ResourceID: persistentTestServerID,
				ResourceName: pgtype.Text{String: "survival", Valid: true}},
			wantTarget: db.InsertAuditEventParams{Action: "server_groups.create", ResourceType: "server_groups", ResourceID: conversionAuditTargetGroupID,
				ResourceName: pgtype.Text{String: "lobby", Valid: true}},
			wantLink: `{"from": null, "to": "` + conversionAuditTargetGroupID + `"}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newConversionAuditDB(t)

			response := conversionAuditCalls[test.name].serve(t, d.request())

			require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
			require.Equal(t, test.wantLog, d.transactionLog())
			require.Len(t, d.audits, 2)
			for i, want := range []db.InsertAuditEventParams{test.wantSource, test.wantTarget} {
				got := d.audits[i]
				require.Equal(t, want.Action, got.Action)
				require.Equal(t, want.ResourceType, got.ResourceType)
				require.Equal(t, want.ResourceID, got.ResourceID)
				require.Equal(t, want.ResourceName, got.ResourceName)
				require.Equal(t, "user-1", got.ActorID)
			}
			var sourceChanges map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(d.audits[0].Changes, &sourceChanges))
			link := "persistent_server_id"
			if test.wantSource.ResourceType == "persistent_servers" {
				link = "server_group_id"
			}
			require.JSONEq(t, test.wantLink, string(sourceChanges[link]))
			require.JSONEq(t, `{"from": 20, "to": null}`, string(sourceChanges["max_players"]))
			var targetChanges map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(d.audits[1].Changes, &targetChanges))
			require.JSONEq(t, `{"from": null, "to": 20}`, string(targetChanges["max_players"]), "the target is recorded like a create")
			requireNoPersistentServerSecrets(t, d)
		})
	}
}

func TestConversionHandlersRecordNothingOnRejection(t *testing.T) {
	for name, call := range conversionAuditCalls {
		t.Run(name+" from an active source", func(t *testing.T) {
			d := newConversionAuditDB(t)
			d.group.Active = true
			d.locked.Active = true

			response := call.serve(t, d.request())

			require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
			require.Empty(t, d.audits)
			require.NotContains(t, d.log, "Commit")
		})
	}
}

func TestConversionHandlersRollBackWhenAuditFails(t *testing.T) {
	for name, call := range conversionAuditCalls {
		t.Run(name, func(t *testing.T) {
			d := newConversionAuditDB(t)
			d.auditErr = errors.New("audit insert failed")

			response := call.serve(t, d.request())

			require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
			require.Equal(t, []string{"InsertAuditEvent", "Rollback"}, d.log[len(d.log)-2:],
				"the failed insert must roll back the conversion")
			require.NotContains(t, d.log, "Commit")
		})
	}
}
