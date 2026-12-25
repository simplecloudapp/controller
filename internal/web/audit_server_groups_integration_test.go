//go:build integration

package web

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

const serverGroupAuditIntegrationBody = `{
	"name": "timestamp-group", "type": "SERVER", "min_memory": 512, "max_memory": 1024, "max_players": 42, "tags": [],
	"deployment": {"strategy": "REPLACE", "hosts": []},
	"scaling": {"min_servers": 0, "max_servers": 1, "scaling_mode": "SERVERS", "available_slots": 10, "player_threshold": 0.8, "scale_down": {"idle_time": "3m", "ignore_players": false}},
	"workflows": {"when": {"start": [], "stop": []}, "manual": []},
	"source": {"type": "image", "image": "example/group"},
	"properties": {},
	"active": false
}`

// timestampGroupID is the ID of seedPatchTimestampFixture's server group.
const timestampGroupID = "20000000-0000-0000-0000-000000000001"

// setTimestampGroupSlots switches the fixture's group to SLOTS scaling, which
// rolling restarts require.
const setTimestampGroupSlots = `UPDATE server_groups SET scaling_config = '{"min_servers":0,"max_servers":1,"scaling_mode":"SLOTS","available_slots":10,"player_threshold":0.8}' WHERE id = '` + timestampGroupID + `'`

// freeTimestampGroup removes the server that keeps the fixture's group in use.
const freeTimestampGroup = `DELETE FROM servers WHERE server_group_id = '20000000-0000-0000-0000-000000000001'`

// setTimestampGroupProperties gives the fixture's group a property.
const setTimestampGroupProperties = `UPDATE server_groups SET properties = '{"token": "secret"}' WHERE id = '20000000-0000-0000-0000-000000000001'`

type serverGroupAuditIntegrationCase struct {
	name    string
	method  string
	handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	body    string
	// withoutGroupID sends no server_group_id query parameter.
	withoutGroupID bool
	// prepare runs before the request, for example to free the group.
	prepare string
}

func (c serverGroupAuditIntegrationCase) serve(t *testing.T, scoped *HTTPNetworkScopedRequest, groupID pgtype.UUID) *httptest.ResponseRecorder {
	t.Helper()
	path := "/v0/server-groups"
	if !c.withoutGroupID {
		path += "?server_group_id=" + groupID.String()
	}
	recorder := httptest.NewRecorder()
	c.handler(scoped, recorder, httptest.NewRequestWithContext(t.Context(), c.method, path, strings.NewReader(c.body)))
	return recorder
}

func TestServerGroupWritesRecordAuditEvents(t *testing.T) {
	for _, test := range []struct {
		serverGroupAuditIntegrationCase
		wantAction  string
		wantChanges string
		// wantFields lists the changed fields when the values are not checked.
		wantFields []string
	}{
		{
			serverGroupAuditIntegrationCase: serverGroupAuditIntegrationCase{
				name: "patch", method: http.MethodPatch, body: `{"max_players": 42}`,
				handler: (*HTTPNetworkScopedRequest).handlePatchServerGroup,
			},
			wantAction:  "server_groups.update",
			wantChanges: `{"max_players": {"from": 20, "to": 42}}`,
		},
		{
			serverGroupAuditIntegrationCase: serverGroupAuditIntegrationCase{
				name: "update", method: http.MethodPut, body: serverGroupAuditIntegrationBody,
				handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroup,
			},
			wantAction:  "server_groups.update",
			wantChanges: `{"max_players": {"from": 20, "to": 42}, "active": {"from": true, "to": false}}`,
		},
		{
			serverGroupAuditIntegrationCase: serverGroupAuditIntegrationCase{
				name: "delete", method: http.MethodDelete,
				handler: (*HTTPNetworkScopedRequest).handleDeleteServerGroup,
				prepare: freeTimestampGroup,
			},
			wantAction: "server_groups.delete",
			wantFields: slices.Collect(maps.Keys(serverGroupAuditFields)),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture, err := seedPatchTimestampFixture(t.Context(), database)
				require.NoError(t, err)
				if test.prepare != "" {
					_, err = database.Exec(t.Context(), test.prepare)
					require.NoError(t, err)
				}
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

				response := test.serve(t, scoped, fixture.serverGroupID)

				require.Less(t, response.Code, 300, response.Body.String())
				events := listAllAuditEvents(t, scoped)
				require.Len(t, events, 1)
				event := events[0]
				require.Equal(t, test.wantAction, event.Action)
				require.Equal(t, "server_groups", event.ResourceType)
				require.Equal(t, fixture.serverGroupID.String(), event.ResourceID)
				require.Equal(t, pgtype.Text{String: "timestamp-group", Valid: true}, event.ResourceName)
				require.Equal(t, "api_key", event.ActorType)
				require.Equal(t, patchTimestampAPIKeyID, event.ActorID)
				if test.wantChanges != "" {
					require.JSONEq(t, test.wantChanges, string(event.Changes))
				}
				if test.wantFields != nil {
					requireAuditChangedFields(t, event, test.wantFields, "source.blueprint")
				}
				require.NotContains(t, string(event.Changes), "example/group", "images are redacted")
				require.NotContains(t, string(event.Changes), "secret", "properties are not recorded")
				return nil
			}))
		})
	}
}

func TestServerGroupPropertyWritesRecordNothing(t *testing.T) {
	for _, test := range []struct {
		serverGroupAuditIntegrationCase
		wantProperties string
	}{
		{
			serverGroupAuditIntegrationCase: serverGroupAuditIntegrationCase{
				name: "replace", method: http.MethodPut, body: `{"properties": {"token": "secret"}}`,
				handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroupProperties,
			},
			wantProperties: `{"token": "secret"}`,
		},
		{
			serverGroupAuditIntegrationCase: serverGroupAuditIntegrationCase{
				name: "merge", method: http.MethodPatch, body: `{"properties": {"token": "secret"}}`,
				handler: (*HTTPNetworkScopedRequest).handlePatchServerGroupProperties,
			},
			wantProperties: `{"token": "secret"}`,
		},
		{
			serverGroupAuditIntegrationCase: serverGroupAuditIntegrationCase{
				name: "delete", method: http.MethodDelete, body: `{"keys": ["token"]}`,
				handler: (*HTTPNetworkScopedRequest).handleDeleteServerGroupProperties,
				prepare: setTimestampGroupProperties,
			},
			wantProperties: `{}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture, err := seedPatchTimestampFixture(t.Context(), database)
				require.NoError(t, err)
				if test.prepare != "" {
					_, err = database.Exec(t.Context(), test.prepare)
					require.NoError(t, err)
				}
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

				response := test.serve(t, scoped, fixture.serverGroupID)

				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				stored, err := db.New(database).GetServerGroup(t.Context(), fixture.serverGroupID)
				require.NoError(t, err)
				require.JSONEq(t, test.wantProperties, string(stored.Properties))
				require.Empty(t, listAllAuditEvents(t, scoped))
				return nil
			}))
		})
	}
}

func TestServerGroupCreateRecordsAuditEvent(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		fixture, err := seedPatchTimestampFixture(t.Context(), database)
		require.NoError(t, err)
		scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
		create := serverGroupAuditIntegrationCase{
			method: http.MethodPost, withoutGroupID: true,
			body:    strings.Replace(serverGroupAuditIntegrationBody, `"timestamp-group"`, `"created-group"`, 1),
			handler: (*HTTPNetworkScopedRequest).handleCreateServerGroup,
		}

		response := create.serve(t, scoped, pgtype.UUID{})

		require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
		created, err := scoped.queries.GetServerGroupByName(t.Context(), "created-group")
		require.NoError(t, err)
		events := listAllAuditEvents(t, scoped)
		require.Len(t, events, 1)
		require.Equal(t, "server_groups.create", events[0].Action)
		require.Equal(t, created.ID.String(), events[0].ResourceID)
		require.Equal(t, pgtype.Text{String: "created-group", Valid: true}, events[0].ResourceName)
		requireAuditChangedFields(t, events[0], slices.Collect(maps.Keys(serverGroupAuditFields)), "source.blueprint")
		return nil
	}))
}

func TestDeletingAServerGroupInUseRecordsNoAuditEvent(t *testing.T) {
	deleteGroup := serverGroupAuditIntegrationCase{method: http.MethodDelete, handler: (*HTTPNetworkScopedRequest).handleDeleteServerGroup}
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		fixture, err := seedPatchTimestampFixture(t.Context(), database)
		require.NoError(t, err)
		scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

		response := deleteGroup.serve(t, scoped, fixture.serverGroupID)

		require.GreaterOrEqual(t, response.Code, 400)
		require.Less(t, response.Code, 500, response.Body.String())
		require.Empty(t, listAllAuditEvents(t, scoped))
		return nil
	}))
}

// auditCollisionEventID is the ID of a seeded audit event. Handing it out as
// the next event ID makes the handler's insert fail with a real primary key
// violation.
const auditCollisionEventID = "74000000-0000-0000-0000-0000000000ff"

func TestServerGroupWritesRollBackWhenAuditInsertFails(t *testing.T) {
	for _, test := range []struct {
		serverGroupAuditIntegrationCase
		// requireUnchanged checks that the write's own rows are absent.
		requireUnchanged func(*testing.T, *HTTPNetworkScopedRequest, pgtype.UUID)
	}{
		{
			serverGroupAuditIntegrationCase: serverGroupAuditIntegrationCase{
				name: "create", method: http.MethodPost, withoutGroupID: true,
				body:    strings.Replace(serverGroupAuditIntegrationBody, `"timestamp-group"`, `"created-group"`, 1),
				handler: (*HTTPNetworkScopedRequest).handleCreateServerGroup,
			},
			requireUnchanged: func(t *testing.T, scoped *HTTPNetworkScopedRequest, _ pgtype.UUID) {
				_, err := scoped.queries.GetServerGroupByName(t.Context(), "created-group")
				require.ErrorIs(t, err, pgx.ErrNoRows, "the created group must roll back")
			},
		},
		{serverGroupAuditIntegrationCase: serverGroupAuditIntegrationCase{
			name: "update", method: http.MethodPut, body: serverGroupAuditIntegrationBody,
			handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroup,
		}},
		{serverGroupAuditIntegrationCase: serverGroupAuditIntegrationCase{
			name: "patch", method: http.MethodPatch, body: `{"max_players": 42}`,
			handler: (*HTTPNetworkScopedRequest).handlePatchServerGroup,
		}},
		{serverGroupAuditIntegrationCase: serverGroupAuditIntegrationCase{
			name: "delete", method: http.MethodDelete, prepare: freeTimestampGroup,
			handler: (*HTTPNetworkScopedRequest).handleDeleteServerGroup,
		}},
		{
			serverGroupAuditIntegrationCase: serverGroupAuditIntegrationCase{
				name: "queue start", method: http.MethodPost, body: `{"server_group_id": "` + timestampGroupID + `"}`,
				handler: (*HTTPNetworkScopedRequest).handleQueueServerGroupStart,
			},
			requireUnchanged: func(t *testing.T, scoped *HTTPNetworkScopedRequest, _ pgtype.UUID) {
				starts, err := scoped.queries.GetManualServerStarts(t.Context())
				require.NoError(t, err)
				require.Empty(t, starts, "the queued start must roll back")
			},
		},
		{
			serverGroupAuditIntegrationCase: serverGroupAuditIntegrationCase{
				name: "start rolling restart", method: http.MethodPost, body: `{"server_group_id": "` + timestampGroupID + `"}`,
				prepare: setTimestampGroupSlots,
				handler: (*HTTPNetworkScopedRequest).handleStartRollingRestart,
			},
			requireUnchanged: func(t *testing.T, scoped *HTTPNetworkScopedRequest, groupID pgtype.UUID) {
				_, err := scoped.queries.GetRollingRestart(t.Context(), groupID)
				require.ErrorIs(t, err, pgx.ErrNoRows, "the rolling restart must roll back")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture, err := seedPatchTimestampFixture(t.Context(), database)
				require.NoError(t, err)
				if test.prepare != "" {
					_, err = database.Exec(t.Context(), test.prepare)
					require.NoError(t, err)
				}
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				seeded := seedAuditCollisionEvent(t, scoped)
				scoped.idGenerator = &auditIDGenerator{id: auditCollisionEventID}
				before, err := db.New(database).GetServerGroup(t.Context(), fixture.serverGroupID)
				require.NoError(t, err)

				response := test.serve(t, scoped, fixture.serverGroupID)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				after, err := db.New(database).GetServerGroup(t.Context(), fixture.serverGroupID)
				require.NoError(t, err, "the group must still exist")
				require.Equal(t, before, after, "the write must roll back with the failed audit insert")
				if test.requireUnchanged != nil {
					test.requireUnchanged(t, scoped, fixture.serverGroupID)
				}
				require.Equal(t, []db.AuditEvent{seeded}, listAllAuditEvents(t, scoped),
					"no audit event may be added")
				return nil
			}))
		})
	}
}

// failServerGroupCommits makes every transaction that writes a server group
// fail at commit, after all of its statements have succeeded.
const failServerGroupCommits = `
CREATE FUNCTION fail_server_group_commit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	RAISE EXCEPTION 'server group commit failed';
END
$$;
CREATE CONSTRAINT TRIGGER fail_server_group_commit
	AFTER INSERT OR UPDATE OR DELETE ON server_groups
	DEFERRABLE INITIALLY DEFERRED
	FOR EACH ROW EXECUTE FUNCTION fail_server_group_commit();`

// TestServerGroupWritesRecordNoAuditEventWhenCommitFails runs the handlers on
// a pool rather than inside a fixture transaction, so an audit event recorded
// outside the write's transaction would survive the failed commit.
func TestServerGroupWritesRecordNoAuditEventWhenCommitFails(t *testing.T) {
	for _, test := range []serverGroupAuditIntegrationCase{
		{
			name: "create", method: http.MethodPost, withoutGroupID: true,
			body:    strings.Replace(serverGroupAuditIntegrationBody, `"timestamp-group"`, `"created-group"`, 1),
			handler: (*HTTPNetworkScopedRequest).handleCreateServerGroup,
		},
		{name: "update", method: http.MethodPut, body: serverGroupAuditIntegrationBody, handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroup},
		{name: "patch", method: http.MethodPatch, body: `{"max_players": 42}`, handler: (*HTTPNetworkScopedRequest).handlePatchServerGroup},
		{name: "delete", method: http.MethodDelete, prepare: freeTimestampGroup, handler: (*HTTPNetworkScopedRequest).handleDeleteServerGroup},
		// Properties are not audited, but a failed commit must still leave
		// them unchanged and fail the request.
		{
			name: "replace properties", method: http.MethodPut, body: `{"properties": {"token": "secret"}}`,
			handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroupProperties,
		},
		{
			name: "merge properties", method: http.MethodPatch, body: `{"properties": {"token": "secret"}}`,
			handler: (*HTTPNetworkScopedRequest).handlePatchServerGroupProperties,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, cleanup()) })
			fixture, err := seedPatchTimestampFixture(t.Context(), database.DB())
			require.NoError(t, err)
			if test.prepare != "" {
				_, err = database.DB().Exec(t.Context(), test.prepare)
				require.NoError(t, err)
			}
			_, err = database.DB().Exec(t.Context(), failServerGroupCommits)
			require.NoError(t, err)
			scoped := newPatchTimestampRequest(t, database.Pool(), fixture.networkID, time.Now())
			before, err := db.New(database.DB()).GetServerGroupsForNetwork(t.Context(), fixture.networkID)
			require.NoError(t, err)

			response := test.serve(t, scoped, fixture.serverGroupID)

			require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
			after, err := db.New(database.DB()).GetServerGroupsForNetwork(t.Context(), fixture.networkID)
			require.NoError(t, err)
			require.Equal(t, before, after, "the write must not commit")
			require.Empty(t, listAllAuditEvents(t, scoped), "the audit event must roll back with the write")
		})
	}
}

// seedAuditCollisionEvent stores an audit event with auditCollisionEventID
// and returns it as stored.
func seedAuditCollisionEvent(t *testing.T, scoped *HTTPNetworkScopedRequest) db.AuditEvent {
	t.Helper()
	require.NoError(t, scoped.queries.InsertAuditEvent(t.Context(), db.InsertAuditEventParams{
		ID:           mustScanUUID(t, auditCollisionEventID),
		OccurredAt:   pgtype.Timestamptz{Time: time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC), Valid: true},
		ActorType:    "user",
		ActorID:      "seed",
		Action:       "server_groups.seed",
		ResourceType: "server_groups",
		ResourceID:   "seed",
	}))
	events := listAllAuditEvents(t, scoped)
	require.Len(t, events, 1)
	return events[0]
}

// requireAuditChangedFields checks that event changed exactly want, minus
// the names in except.
func requireAuditChangedFields(t *testing.T, event db.AuditEvent, want []string, except ...string) {
	t.Helper()
	var changes map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(event.Changes, &changes))
	want = slices.DeleteFunc(slices.Clone(want), func(name string) bool { return slices.Contains(except, name) })
	require.ElementsMatch(t, want, slices.Collect(maps.Keys(changes)))
}

func TestServerGroupQueueAndRollingRestartRecordAuditEvents(t *testing.T) {
	const groupID = timestampGroupID
	const slots = setTimestampGroupSlots
	for _, test := range []struct {
		name       string
		method     string
		path       string
		body       string
		prepare    string
		handler    func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
		wantAction string
	}{
		{name: "queue start", method: http.MethodPost, path: "/v0/server-groups/start-queue", body: `{"server_group_id": "` + groupID + `"}`,
			handler: (*HTTPNetworkScopedRequest).handleQueueServerGroupStart, wantAction: "server_groups.queue_start"},
		{name: "clear start queue", method: http.MethodDelete, path: "/v0/server-groups/start-queue?server_group_id=" + groupID,
			handler: (*HTTPNetworkScopedRequest).handleClearServerGroupStartQueue, wantAction: "server_groups.clear_start_queue"},
		{name: "start rolling restart", method: http.MethodPost, path: "/v0/server-groups/rolling-restart", body: `{"server_group_id": "` + groupID + `"}`, prepare: slots,
			handler: (*HTTPNetworkScopedRequest).handleStartRollingRestart, wantAction: "server_groups.start_rolling_restart"},
		{name: "cancel rolling restart", method: http.MethodDelete, path: "/v0/server-groups/rolling-restart?group_id=" + groupID,
			handler: (*HTTPNetworkScopedRequest).handleCancelRollingRestart, wantAction: "server_groups.cancel_rolling_restart"},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture, err := seedPatchTimestampFixture(t.Context(), database)
				require.NoError(t, err)
				require.Equal(t, groupID, fixture.serverGroupID.String())
				if test.prepare != "" {
					_, err = database.Exec(t.Context(), test.prepare)
					require.NoError(t, err)
				}
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				recorder := httptest.NewRecorder()

				test.handler(scoped, recorder, httptest.NewRequestWithContext(t.Context(), test.method, test.path, strings.NewReader(test.body)))

				require.Less(t, recorder.Code, 300, recorder.Body.String())
				events := listAllAuditEvents(t, scoped)
				require.Len(t, events, 1)
				require.Equal(t, test.wantAction, events[0].Action)
				require.Equal(t, groupID, events[0].ResourceID)
				require.Equal(t, pgtype.Text{String: "timestamp-group", Valid: true}, events[0].ResourceName)
				require.Nil(t, events[0].Changes)
				return nil
			}))
		})
	}
}

func TestServerGroupWritesRepairCorruptStoredConfig(t *testing.T) {
	const scaling = `"scaling": {"min_servers": 0, "max_servers": 1, "scaling_mode": "SERVERS", "available_slots": 10, "player_threshold": 0.8}`
	for _, test := range []serverGroupAuditIntegrationCase{
		{name: "update", method: http.MethodPut, body: serverGroupAuditIntegrationBody, handler: (*HTTPNetworkScopedRequest).handleUpdateServerGroup},
		{name: "patch", method: http.MethodPatch, body: `{` + scaling + `}`, handler: (*HTTPNetworkScopedRequest).handlePatchServerGroup},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture, err := seedPatchTimestampFixture(t.Context(), database)
				require.NoError(t, err)
				// Valid JSONB that no longer decodes as a scaling config.
				_, err = database.Exec(t.Context(), `UPDATE server_groups SET scaling_config = '["corrupt"]' WHERE id = $1`, fixture.serverGroupID)
				require.NoError(t, err)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

				response := test.serve(t, scoped, fixture.serverGroupID)

				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				repaired, err := db.New(database).GetServerGroup(t.Context(), fixture.serverGroupID)
				require.NoError(t, err)
				var repairedScaling models.ScalingConfig
				require.NoError(t, json.Unmarshal(repaired.ScalingConfig, &repairedScaling), "the write repaired the config")
				events := listAllAuditEvents(t, scoped)
				require.Len(t, events, 1)
				require.Equal(t, "server_groups.update", events[0].Action)
				var changes map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(events[0].Changes, &changes))
				require.JSONEq(t, `{"from": null, "to": 1}`, string(changes["scaling.max_servers"]),
					"unreadable before values record the new values from null")
				return nil
			}))
		})
	}
}
