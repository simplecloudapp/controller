package web

import (
	"maps"
	"regexp"
	"slices"
	"testing"

	"controller-v2/internal/audit"
	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// persistentTestOverflowLiteral is valid JSONB that no Go number can hold. The
// decoder quotes it in its error, so it must appear in no audit error or note.
const persistentTestOverflowLiteral = "1e400424242"

var persistentTestActor = audit.Actor{Type: audit.ActorUser, ID: "user-1"}

func TestPersistentServerAuditValuesMapsAPIFields(t *testing.T) {
	values, err := persistentServerAuditValues(persistentTestServer(t))

	require.NoError(t, err)
	require.Equal(t, audit.Fields{
		"name":                 "survival",
		"type":                 "SERVER",
		"min_memory":           int32(512),
		"max_memory":           int32(1024),
		"max_players":          int32(20),
		"priority":             int32(3),
		"tags":                 []string{"main"},
		"active":               true,
		"serverhost_id":        persistentTestServerhostID,
		"workflows.when.start": []string{"prepare"},
		"workflows.when.stop":  []string{},
		"workflows.manual":     []string{"backup"},
		"source.type":          "image",
		"source.image":         auditTestSecretImage,
	}, values)
}

func TestPersistentServerAuditValuesNormalizesAbsentValues(t *testing.T) {
	server := persistentTestServer(t)
	server.Tags = nil
	server.ServerhostID = pgtype.UUID{}
	server.WorkflowsConfig = []byte(`{}`)
	server.SourceType = "blueprint"
	server.Image = pgtype.Text{}
	server.BlueprintID = mustScanUUID(t, auditTestBlueprintID)

	values, err := persistentServerAuditValues(server)

	require.NoError(t, err)
	for _, name := range []string{"tags", "workflows.when.start", "workflows.when.stop", "workflows.manual"} {
		require.NotNil(t, values[name], "%s: a missing list must compare equal to an empty one", name)
	}
	require.NotContains(t, values, "source.image", "an absent image compares as null")
	require.NotContains(t, values, "serverhost_id", "an absent host compares as null")
	require.Equal(t, auditTestBlueprintID, values["source.blueprint"])
}

func TestPersistentServerAuditFieldsCoverEveryValue(t *testing.T) {
	server := persistentTestServer(t)
	server.BlueprintID = mustScanUUID(t, auditTestBlueprintID)
	values, err := persistentServerAuditValues(server)
	require.NoError(t, err)

	require.Equal(t, slices.Sorted(maps.Keys(persistentServerAuditFields)), slices.Sorted(maps.Keys(values)),
		"every mapped value needs a policy, and every policy a value")
	snakeCasePath := regexp.MustCompile(`^[a-z_]+(\.[a-z_]+)*$`)
	for name := range persistentServerAuditFields {
		require.Regexp(t, snakeCasePath, name)
	}
	require.Equal(t, audit.Redact, persistentServerAuditFields["source.image"], "source.image must be redacted")
	require.NotContains(t, persistentServerAuditFields, "properties", "properties change too often to record")
}

func TestPersistentServerAuditValuesNeverQuoteUnreadableValues(t *testing.T) {
	for _, test := range []struct {
		name    string
		corrupt func(*db.PersistentServer)
		want    error
	}{
		{name: "workflows syntax", corrupt: func(s *db.PersistentServer) { s.WorkflowsConfig = []byte(`{`) }, want: errPersistentServerWorkflowsUnreadable},
		{name: "workflows shape", corrupt: func(s *db.PersistentServer) {
			s.WorkflowsConfig = []byte(`{"manual": "` + auditTestSecretProperty + `"}`)
		}, want: errPersistentServerWorkflowsUnreadable},
		{name: "workflows overflow", corrupt: func(s *db.PersistentServer) {
			s.WorkflowsConfig = []byte(`{"manual": ` + persistentTestOverflowLiteral + `}`)
		}, want: errPersistentServerWorkflowsUnreadable},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := persistentTestServer(t)
			test.corrupt(&server)

			_, err := persistentServerAuditValues(server)

			require.ErrorIs(t, err, test.want)
			require.Equal(t, test.want.Error(), err.Error(), "the error carries no decoder detail")
			require.NotContains(t, err.Error(), auditTestSecretProperty)
			require.NotContains(t, err.Error(), persistentTestOverflowLiteral)
		})
	}
}

func TestPersistentServerWriteAuditDraft(t *testing.T) {
	before := persistentTestServer(t)
	after := persistentTestServer(t)
	after.Name = "survival-2"
	after.MaxPlayers = 40
	after.ServerhostID = pgtype.UUID{}
	after.WorkflowsConfig = []byte(`{"when":{"start":["prepare"],"stop":[]},"manual":[]}`)
	after.Properties = []byte(`{"token": "rotated-` + auditTestSecretProperty + `"}`)
	after.Image = pgtype.Text{String: "rotated-" + auditTestSecretImage, Valid: true}
	propertiesOnly := persistentTestServer(t)
	propertiesOnly.Properties = after.Properties

	for _, test := range []struct {
		name          string
		action        audit.Action
		before, after *db.PersistentServer
		wantAction    audit.Action
		wantName      string
		wantChanges   string
	}{
		{
			name:       "update records changed fields",
			action:     audit.ActionPersistentServersUpdate,
			before:     &before,
			after:      &after,
			wantAction: "persistent_servers.update",
			wantName:   "survival-2",
			wantChanges: `{
				"name": {"from": "survival", "to": "survival-2"},
				"max_players": {"from": 20, "to": 40},
				"serverhost_id": {"from": "` + persistentTestServerhostID + `", "to": null},
				"workflows.manual": {"from": ["backup"], "to": []},
				"source.image": {"changed": true}
			}`,
		},
		{
			name:       "unchanged update records no changes",
			action:     audit.ActionPersistentServersUpdate,
			before:     &before,
			after:      &before,
			wantAction: "persistent_servers.update",
			wantName:   "survival",
		},
		{
			name:       "properties-only update records no changes",
			action:     audit.ActionPersistentServersUpdate,
			before:     &before,
			after:      &propertiesOnly,
			wantAction: "persistent_servers.update",
			wantName:   "survival",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			draft, err := persistentServerWriteAuditDraft(test.action, test.before, test.after)
			require.NoError(t, err)

			event, err := audit.NewEvent(persistentTestActor, draft)

			require.NoError(t, err)
			require.Equal(t, test.wantAction, event.Action)
			require.Equal(t, audit.Resource{ID: persistentTestServerID, Name: test.wantName}, event.Resource)
			if test.wantChanges == "" {
				require.Nil(t, event.Changes, "an update without recorded changes records null changes")
			} else {
				require.JSONEq(t, test.wantChanges, string(event.Changes))
			}
			require.NotContains(t, string(event.Changes), auditTestSecretProperty)
			require.NotContains(t, string(event.Changes), "registry-password")
		})
	}
}

// corruptPersistentServer returns the test server with a workflows config
// that is valid JSONB but cannot be decoded. It holds a secret and a number
// that overflows float64, which a decoder error would quote.
func corruptPersistentServer(t *testing.T) db.PersistentServer {
	t.Helper()
	server := persistentTestServer(t)
	server.WorkflowsConfig = []byte(`{"when": {"start": ["` + auditTestSecretProperty + `"]}, "manual": ` + persistentTestOverflowLiteral + `}`)
	return server
}
