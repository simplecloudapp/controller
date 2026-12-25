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

const (
	auditTestServerID     = "00000000-0000-0000-0000-0000000000e5"
	auditTestServerhostID = "00000000-0000-0000-0000-0000000000e6"
)

// auditTestServer returns a stored server in the test group with every field
// set. Its audit name is "lobby-3".
func auditTestServer(t *testing.T) db.Server {
	t.Helper()
	return db.Server{
		ID:            mustScanUUID(t, auditTestServerID),
		McNetworkID:   mustScanUUID(t, auditTestNetworkID),
		ServerGroupID: mustScanUUID(t, auditTestGroupID),
		ServerhostID:  mustScanUUID(t, auditTestServerhostID),
		NumericalID:   3,
		Ip:            pgtype.Text{String: "10.0.0.5", Valid: true},
		Port:          pgtype.Int8{Int64: 25565, Valid: true},
		MinMemory:     512,
		MaxMemory:     1024,
		MaxPlayers:    20,
		Properties:    []byte(`{"token": "` + auditTestSecretProperty + `", "nested": {"a": 1}}`),
		State:         "AVAILABLE",
	}
}

func TestServerAuditValuesMapsAPIFields(t *testing.T) {
	values := serverAuditValues(auditTestServer(t))

	require.Equal(t, audit.Fields{
		"server_group_id": auditTestGroupID,
		"serverhost_id":   auditTestServerhostID,
		"numerical_id":    int32(3),
		"ip":              "10.0.0.5",
		"port":            int64(25565),
		"min_memory":      int64(512),
		"max_memory":      int64(1024),
		"max_players":     int64(20),
	}, values)
}

func TestServerAuditValuesLeavesOutAbsentValues(t *testing.T) {
	server := auditTestServer(t)
	server.ServerGroupID = pgtype.UUID{}
	server.ServerhostID = pgtype.UUID{}
	server.Ip = pgtype.Text{}
	server.Port = pgtype.Int8{}

	values := serverAuditValues(server)

	for _, name := range []string{"server_group_id", "persistent_server_id", "serverhost_id", "ip", "port"} {
		require.NotContains(t, values, name, "an absent %s compares as null", name)
	}
}

func TestServerAuditFieldsCoverEveryValue(t *testing.T) {
	server := auditTestServer(t)
	server.PersistentServerID = mustScanUUID(t, auditTestBlueprintID)
	values := serverAuditValues(server)

	require.Equal(t, slices.Sorted(maps.Keys(serverAuditFields)), slices.Sorted(maps.Keys(values)),
		"every mapped value needs a policy, and every policy a value")
	snakeCase := regexp.MustCompile(`^[a-z_]+(\.[a-z_]+)*$`)
	for name := range serverAuditFields {
		require.Regexp(t, snakeCase, name)
	}
	require.NotContains(t, serverAuditFields, "properties", "properties change too often to record")
	require.NotContains(t, serverAuditFields, "state", "game plugins change the state too often to record")
}

func TestServerWriteAuditDraftRecordsNoChangesForAStateOnlyUpdate(t *testing.T) {
	before := auditTestServer(t)
	stateOnly := auditTestServer(t)
	stateOnly.State = "INGAME"
	draft := serverWriteAuditDraft(audit.ActionServersUpdate, "lobby-3", &before, &stateOnly)

	event, err := audit.NewEvent(audit.Actor{Type: audit.ActorUser, ID: "user-1"}, draft)

	require.NoError(t, err)
	require.Equal(t, audit.Action("servers.update"), event.Action)
	require.Equal(t, audit.Resource{ID: auditTestServerID, Name: "lobby-3"}, event.Resource)
	require.Nil(t, event.Changes)
}
