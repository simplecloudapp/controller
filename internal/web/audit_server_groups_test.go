package web

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"testing"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

const (
	auditTestGroupID     = "00000000-0000-0000-0000-0000000000d1"
	auditTestBlueprintID = "00000000-0000-0000-0000-0000000000d2"
	// Values that must never reach an audit event.
	auditTestSecretProperty = "property-secret-value"
	auditTestSecretImage    = "registry-user:registry-password@registry.example.com/lobby:1"
)

// auditTestServerGroup returns a stored image-sourced group with every config
// field set.
func auditTestServerGroup(t *testing.T) db.ServerGroup {
	t.Helper()
	return db.ServerGroup{
		ID:                 mustScanUUID(t, auditTestGroupID),
		McNetworkID:        mustScanUUID(t, auditTestNetworkID),
		Name:               "lobby",
		Type:               "SERVER",
		MinMemory:          512,
		MaxMemory:          1024,
		MaxPlayers:         20,
		Priority:           3,
		Tags:               []string{"hub"},
		Properties:         []byte(`{"token": "` + auditTestSecretProperty + `", "nested": {"a": 1}}`),
		DeploymentStrategy: "whitelist",
		DeploymentConfig:   []byte(`{"strategy":"whitelist","hosts":[{"name":"host-a","priority":1}]}`),
		ScalingConfig:      []byte(`{"min_servers":1,"max_servers":2,"scaling_mode":"SERVERS","available_slots":10,"player_threshold":0.8,"scale_down":{"idle_time":"3m","ignore_players":true}}`),
		WorkflowsConfig:    []byte(`{"when":{"start":["prepare"],"stop":[]},"manual":["backup"]}`),
		SourceType:         "image",
		Image:              pgtype.Text{String: auditTestSecretImage, Valid: true},
		Active:             true,
	}
}

func TestServerGroupAuditValuesMapsAPIFields(t *testing.T) {
	values, err := serverGroupAuditValues(auditTestServerGroup(t))

	require.NoError(t, err)
	require.Equal(t, audit.Fields{
		"name":                              "lobby",
		"type":                              "SERVER",
		"min_memory":                        int32(512),
		"max_memory":                        int32(1024),
		"max_players":                       int32(20),
		"priority":                          int32(3),
		"tags":                              []string{"hub"},
		"active":                            true,
		"deployment.strategy":               "whitelist",
		"deployment.hosts":                  []models.DeploymentHost{{Name: "host-a", Priority: 1}},
		"scaling.min_servers":               1,
		"scaling.max_servers":               2,
		"scaling.scaling_mode":              models.ScalingModeServers,
		"scaling.available_slots":           10,
		"scaling.player_threshold":          0.8,
		"scaling.scale_down.idle_time":      "3m",
		"scaling.scale_down.ignore_players": true,
		"workflows.when.start":              []string{"prepare"},
		"workflows.when.stop":               []string{},
		"workflows.manual":                  []string{"backup"},
		"source.type":                       "image",
		"source.image":                      auditTestSecretImage,
	}, values)
}

func TestServerGroupAuditValuesNormalizesAbsentValues(t *testing.T) {
	group := auditTestServerGroup(t)
	group.Tags = nil
	group.DeploymentConfig = []byte(`{"strategy":"whitelist"}`)
	group.WorkflowsConfig = []byte(`{}`)
	group.SourceType = "blueprint"
	group.Image = pgtype.Text{}
	group.BlueprintID = mustScanUUID(t, auditTestBlueprintID)

	values, err := serverGroupAuditValues(group)

	require.NoError(t, err)
	for _, name := range []string{"tags", "deployment.hosts", "workflows.when.start", "workflows.when.stop", "workflows.manual"} {
		require.NotNil(t, values[name], "%s: a missing list must compare equal to an empty one", name)
	}
	require.NotContains(t, values, "source.image", "an absent image compares as null")
	require.Equal(t, auditTestBlueprintID, values["source.blueprint"])
}

func TestServerGroupAuditFieldsCoverEveryValue(t *testing.T) {
	group := auditTestServerGroup(t)
	group.BlueprintID = mustScanUUID(t, auditTestBlueprintID)
	values, err := serverGroupAuditValues(group)
	require.NoError(t, err)

	require.Equal(t, slices.Sorted(maps.Keys(serverGroupAuditFields)), slices.Sorted(maps.Keys(values)),
		"every mapped value needs a policy, and every policy a value")
	snakeCasePath := regexp.MustCompile(`^[a-z_]+(\.[a-z_]+)*$`)
	for name := range serverGroupAuditFields {
		require.Regexp(t, snakeCasePath, name)
	}
	require.Equal(t, audit.Redact, serverGroupAuditFields["source.image"], "source.image must be redacted")
	require.NotContains(t, serverGroupAuditFields, "properties", "properties change too often to record")
}

func TestServerGroupAuditDecodeErrorsNeverQuoteStoredValues(t *testing.T) {
	// json.Unmarshal quotes an overflowing number in full in its error.
	const sentinel = "7319468250731946825"
	const overflow = sentinel + "e400"
	for _, test := range []struct {
		name    string
		corrupt func(*db.ServerGroup)
	}{
		{name: "deployment", corrupt: func(g *db.ServerGroup) {
			g.DeploymentConfig = []byte(`{"strategy": "whitelist", "hosts": [{"name": "a", "priority": ` + overflow + `}]}`)
		}},
		{name: "scaling", corrupt: func(g *db.ServerGroup) { g.ScalingConfig = []byte(`{"max_servers": ` + overflow + `}`) }},
		{name: "workflows", corrupt: func(g *db.ServerGroup) { g.WorkflowsConfig = []byte(`{"manual": ` + overflow + `}`) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			corrupt := auditTestServerGroup(t)
			test.corrupt(&corrupt)
			valid := auditTestServerGroup(t)

			_, err := serverGroupAuditValues(corrupt)
			require.ErrorContains(t, err, test.name)
			require.NotContains(t, err.Error(), sentinel)

			_, writeUnreadable := serverGroupWriteAuditDraft(audit.ActionServerGroupsUpdate, &corrupt, &valid)
			wide := wideevent.NewHTTPEvent(http.MethodPut, "/v0/server-groups")
			noteUnreadableAuditValues(wideevent.WithEvent(t.Context(), wide), writeUnreadable)

			require.Error(t, writeUnreadable)
			require.NotContains(t, writeUnreadable.Error(), sentinel)
			fields := wide.ToFields()
			require.NotEmpty(t, fields)
			for _, field := range fields {
				require.NotContains(t, field.String, sentinel, "wide event field %s", field.Key)
				require.NotContains(t, fmt.Sprint(field.Interface), sentinel, "wide event field %s", field.Key)
			}
		})
	}
}

func TestServerGroupWriteAuditDraft(t *testing.T) {
	before := auditTestServerGroup(t)
	after := auditTestServerGroup(t)
	after.Name = "lobby-2"
	after.MaxPlayers = 40
	after.ScalingConfig = []byte(`{"min_servers":1,"max_servers":4,"scaling_mode":"SERVERS","available_slots":10,"player_threshold":0.8,"scale_down":{"idle_time":"3m","ignore_players":true}}`)
	after.Properties = []byte(`{"token": "rotated-` + auditTestSecretProperty + `"}`)
	after.Image = pgtype.Text{String: "rotated-" + auditTestSecretImage, Valid: true}
	propertiesOnly := auditTestServerGroup(t)
	propertiesOnly.Properties = after.Properties

	for _, test := range []struct {
		name          string
		action        audit.Action
		before, after *db.ServerGroup
		wantAction    audit.Action
		wantName      string
		wantChanges   string
	}{
		{
			name:       "update records changed fields",
			action:     audit.ActionServerGroupsUpdate,
			before:     &before,
			after:      &after,
			wantAction: "server_groups.update",
			wantName:   "lobby-2",
			wantChanges: `{
				"name": {"from": "lobby", "to": "lobby-2"},
				"max_players": {"from": 20, "to": 40},
				"scaling.max_servers": {"from": 2, "to": 4},
				"source.image": {"changed": true}
			}`,
		},
		{
			name:        "unchanged update records no changes",
			action:      audit.ActionServerGroupsUpdate,
			before:      &before,
			after:       &before,
			wantAction:  "server_groups.update",
			wantName:    "lobby",
			wantChanges: ``,
		},
		{
			name:       "properties-only update records no changes",
			action:     audit.ActionServerGroupsUpdate,
			before:     &before,
			after:      &propertiesOnly,
			wantAction: "server_groups.update",
			wantName:   "lobby",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			draft, err := serverGroupWriteAuditDraft(test.action, test.before, test.after)
			require.NoError(t, err)

			event, err := audit.NewEvent(audit.Actor{Type: audit.ActorUser, ID: "user-1"}, draft)

			require.NoError(t, err)
			require.Equal(t, test.wantAction, event.Action)
			require.Equal(t, audit.Resource{ID: auditTestGroupID, Name: test.wantName}, event.Resource)
			if test.wantChanges == "" {
				require.Nil(t, event.Changes)
			} else {
				require.JSONEq(t, test.wantChanges, string(event.Changes))
			}
			require.NotContains(t, string(event.Changes), auditTestSecretProperty)
			require.NotContains(t, string(event.Changes), auditTestSecretImage)
			require.NotContains(t, string(event.Changes), "registry-password")
		})
	}
}

// corruptServerGroup returns the test group with a scaling config that is
// valid JSON but cannot be decoded, holding a secret.
func corruptServerGroup(t *testing.T) db.ServerGroup {
	t.Helper()
	group := auditTestServerGroup(t)
	group.ScalingConfig = []byte(`["` + auditTestSecretProperty + `"]`)
	return group
}
