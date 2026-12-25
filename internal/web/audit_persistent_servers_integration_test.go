//go:build integration

package web

import (
	"encoding/json"
	"fmt"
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
	natsgo "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// persistentAuditIntegrationBody replaces the fixture's persistent server,
// changing max_players and active.
const persistentAuditIntegrationBody = `{
	"name": "timestamp-persistent", "type": "SERVER", "min_memory": 512, "max_memory": 1024, "max_players": 42, "tags": [],
	"workflows": {"when": {"start": [], "stop": []}, "manual": []},
	"source": {"type": "image", "image": "example/persistent"},
	"properties": {},
	"active": false
}`

// setTimestampPersistentProperties gives the fixture's persistent server a property.
const setTimestampPersistentProperties = `UPDATE persistent_servers SET properties = '{"token": "secret"}' WHERE id = '30000000-0000-0000-0000-000000000001'`

// failNextPersistentAuditInsert makes the request's audit insert fail in the
// database with a primary key violation: it seeds an audit event and hands
// out that event's ID next.
func failNextPersistentAuditInsert(t *testing.T, scoped *HTTPNetworkScopedRequest) {
	t.Helper()
	seedAuditCollisionEvent(t, scoped)
	scoped.idGenerator = &auditIDGenerator{id: auditCollisionEventID}
}

// requireOnlyCollidingPersistentAuditEvent checks that the request added no
// audit event to the one failNextPersistentAuditInsert seeded.
func requireOnlyCollidingPersistentAuditEvent(t *testing.T, scoped *HTTPNetworkScopedRequest) {
	t.Helper()
	events := listAllAuditEvents(t, scoped)
	require.Len(t, events, 1, "no audit event may be added")
	require.Equal(t, auditCollisionEventID, events[0].ID.String())
}

type persistentAuditIntegrationCase struct {
	name    string
	method  string
	path    string
	handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	body    string
	// withoutServerID sends no persistent_server_id query parameter.
	withoutServerID bool
	// prepare runs before the request, for example to set properties.
	prepare string
}

func (c persistentAuditIntegrationCase) serve(t *testing.T, scoped *HTTPNetworkScopedRequest, serverID pgtype.UUID) *httptest.ResponseRecorder {
	t.Helper()
	path := c.path
	if path == "" {
		path = "/v0/persistent-servers"
	}
	if !c.withoutServerID {
		path += "?persistent_server_id=" + serverID.String()
	}
	recorder := httptest.NewRecorder()
	c.handler(scoped, recorder, httptest.NewRequestWithContext(t.Context(), c.method, path, strings.NewReader(c.body)))
	return recorder
}

func persistentAuditIntegrationWrites() []persistentAuditIntegrationCase {
	return []persistentAuditIntegrationCase{
		{name: "patch", method: http.MethodPatch, body: `{"max_players": 42}`, handler: (*HTTPNetworkScopedRequest).handlePatchPersistentServer},
		{name: "update", method: http.MethodPut, body: persistentAuditIntegrationBody, handler: (*HTTPNetworkScopedRequest).handleUpdatePersistentServer},
		{name: "delete", method: http.MethodDelete, handler: (*HTTPNetworkScopedRequest).handleDeletePersistentServer},
	}
}

func TestPersistentServerWritesRecordAuditEvents(t *testing.T) {
	want := map[string]struct {
		action  string
		changes string
		// fields lists the changed fields when the values are not checked.
		fields []string
	}{
		"patch":  {action: "persistent_servers.update", changes: `{"max_players": {"from": 20, "to": 42}}`},
		"update": {action: "persistent_servers.update", changes: `{"max_players": {"from": 20, "to": 42}, "active": {"from": true, "to": false}}`},
		"delete": {action: "persistent_servers.delete", fields: slices.DeleteFunc(slices.Collect(maps.Keys(persistentServerAuditFields)),
			func(name string) bool { return name == "source.blueprint" || name == "serverhost_id" })},
	}
	for _, test := range persistentAuditIntegrationWrites() {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture, err := seedPatchTimestampFixture(t.Context(), database)
				require.NoError(t, err)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

				response := test.serve(t, scoped, fixture.persistentServerID)

				require.Less(t, response.Code, 300, response.Body.String())
				events := listAllAuditEvents(t, scoped)
				require.Len(t, events, 1)
				event := events[0]
				require.Equal(t, want[test.name].action, event.Action)
				require.Equal(t, "persistent_servers", event.ResourceType)
				require.Equal(t, fixture.persistentServerID.String(), event.ResourceID)
				require.Equal(t, pgtype.Text{String: "timestamp-persistent", Valid: true}, event.ResourceName)
				require.Equal(t, "api_key", event.ActorType)
				require.Equal(t, patchTimestampAPIKeyID, event.ActorID)
				if want[test.name].changes != "" {
					require.JSONEq(t, want[test.name].changes, string(event.Changes))
				} else {
					requirePersistentAuditChangedFields(t, event.Changes, want[test.name].fields)
				}
				require.NotContains(t, string(event.Changes), "example/persistent", "images are redacted")
				return nil
			}))
		})
	}
}

func TestPersistentServerCreateRecordsAuditEvent(t *testing.T) {
	require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
		fixture, err := seedPatchTimestampFixture(t.Context(), database)
		require.NoError(t, err)
		scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
		create := persistentAuditIntegrationCase{
			method: http.MethodPost, withoutServerID: true,
			body: strings.Replace(
				strings.Replace(persistentAuditIntegrationBody, `"timestamp-persistent"`, `"created-persistent"`, 1),
				`"properties": {}`, `"properties": {"token": "secret"}`, 1),
			handler: (*HTTPNetworkScopedRequest).handleCreatePersistentServer,
		}

		response := create.serve(t, scoped, pgtype.UUID{})

		require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
		created, err := scoped.queries.GetPersistentServerByName(t.Context(), "created-persistent")
		require.NoError(t, err)
		events := listAllAuditEvents(t, scoped)
		require.Len(t, events, 1)
		require.Equal(t, "persistent_servers.create", events[0].Action)
		require.Equal(t, created.ID.String(), events[0].ResourceID)
		require.Equal(t, pgtype.Text{String: "created-persistent", Valid: true}, events[0].ResourceName)
		requirePersistentAuditChangedFields(t, events[0].Changes, slices.DeleteFunc(slices.Collect(maps.Keys(persistentServerAuditFields)),
			func(name string) bool { return name == "source.blueprint" || name == "serverhost_id" }))
		require.NotContains(t, string(events[0].Changes), "secret", "properties are not recorded")
		return nil
	}))
}

func TestPersistentServerWritesRollBackWhenAuditInsertFails(t *testing.T) {
	create := persistentAuditIntegrationCase{
		name: "create", method: http.MethodPost, withoutServerID: true,
		body:    strings.Replace(persistentAuditIntegrationBody, `"timestamp-persistent"`, `"created-persistent"`, 1),
		handler: (*HTTPNetworkScopedRequest).handleCreatePersistentServer,
	}
	for _, test := range append(persistentAuditIntegrationWrites(), create) {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture, err := seedPatchTimestampFixture(t.Context(), database)
				require.NoError(t, err)
				before, err := db.New(database).GetPersistentServerByUniqueId(t.Context(), fixture.persistentServerID)
				require.NoError(t, err)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())
				failNextPersistentAuditInsert(t, scoped)

				response := test.serve(t, scoped, fixture.persistentServerID)

				require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
				after, err := db.New(database).GetPersistentServerByUniqueId(t.Context(), fixture.persistentServerID)
				require.NoError(t, err, "the persistent server must still exist")
				require.Equal(t, before, after, "the write must roll back with the failed audit insert")
				_, err = scoped.queries.GetPersistentServerByName(t.Context(), "created-persistent")
				require.ErrorIs(t, err, pgx.ErrNoRows, "a created server must roll back")
				requireOnlyCollidingPersistentAuditEvent(t, scoped)
				return nil
			}))
		})
	}
}

func TestPersistentServerWritesRepairCorruptStoredConfig(t *testing.T) {
	const workflows = `"workflows": {"when": {"start": [], "stop": []}, "manual": []}`
	for _, test := range []persistentAuditIntegrationCase{
		{name: "update", method: http.MethodPut, body: persistentAuditIntegrationBody, handler: (*HTTPNetworkScopedRequest).handleUpdatePersistentServer},
		{name: "patch", method: http.MethodPatch, body: `{` + workflows + `, "max_players": 42}`, handler: (*HTTPNetworkScopedRequest).handlePatchPersistentServer},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture, err := seedPatchTimestampFixture(t.Context(), database)
				require.NoError(t, err)
				// Valid JSONB that no longer decodes as a workflows config.
				_, err = database.Exec(t.Context(), `UPDATE persistent_servers SET workflows_config = '["corrupt"]' WHERE id = $1`, fixture.persistentServerID)
				require.NoError(t, err)
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

				response := test.serve(t, scoped, fixture.persistentServerID)

				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				repaired, err := db.New(database).GetPersistentServerByUniqueId(t.Context(), fixture.persistentServerID)
				require.NoError(t, err)
				var repairedWorkflows models.WorkflowsConfig
				require.NoError(t, json.Unmarshal(repaired.WorkflowsConfig, &repairedWorkflows), "the write repaired the config")
				events := listAllAuditEvents(t, scoped)
				require.Len(t, events, 1)
				require.Equal(t, "persistent_servers.update", events[0].Action)
				var changes map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(events[0].Changes, &changes))
				require.JSONEq(t, `{"from": null, "to": 42}`, string(changes["max_players"]),
					"unreadable before values record the new values from null")
				return nil
			}))
		})
	}
}

func persistentAuditIntegrationPropertyWrites() []persistentAuditIntegrationCase {
	const path = "/v0/persistent-servers/properties"
	return []persistentAuditIntegrationCase{
		{name: "replace properties", method: http.MethodPut, path: path, body: `{"properties": {"token": "secret"}}`, handler: (*HTTPNetworkScopedRequest).handleUpdatePersistentServerProperties},
		{name: "merge properties", method: http.MethodPatch, path: path, body: `{"properties": {"token": "secret"}}`, handler: (*HTTPNetworkScopedRequest).handlePatchPersistentServerProperties},
		{name: "delete properties", method: http.MethodDelete, path: path, body: `{"keys": ["token"]}`, handler: (*HTTPNetworkScopedRequest).handleDeletePersistentServerProperties, prepare: setTimestampPersistentProperties},
	}
}

func TestPersistentServerPropertyWritesRecordNothing(t *testing.T) {
	wantProperties := map[string]string{
		"replace properties": `{"token": "secret"}`,
		"merge properties":   `{"token": "secret"}`,
		"delete properties":  `{}`,
	}
	for _, test := range persistentAuditIntegrationPropertyWrites() {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, webIntegrationEnvironment.Transaction(t.Context(), func(database testsupport.DBTX) error {
				fixture, err := seedPatchTimestampFixture(t.Context(), database)
				require.NoError(t, err)
				if test.prepare != "" {
					_, err = database.Exec(t.Context(), test.prepare)
					require.NoError(t, err)
				}
				scoped := newPatchTimestampRequest(t, database, fixture.networkID, time.Now())

				response := test.serve(t, scoped, fixture.persistentServerID)

				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				stored, err := db.New(database).GetPersistentServerByUniqueId(t.Context(), fixture.persistentServerID)
				require.NoError(t, err)
				require.JSONEq(t, wantProperties[test.name], string(stored.Properties))
				require.Empty(t, listAllAuditEvents(t, scoped))
				return nil
			}))
		})
	}
}

func TestServerConversionsRecordSourceAndTargetAuditEvents(t *testing.T) {
	for _, forward := range []bool{true, false} {
		t.Run(fmt.Sprintf("forward=%t", forward), func(t *testing.T) {
			f := newConversionFixture(t, forward)

			response := f.convert(f.body())

			require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
			var body map[string]any
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
			targetID := body[f.targetColumn()].(string)
			sourceAction, targetAction := "server_groups.convert_to_persistent", "persistent_servers.create"
			sourceType, targetType := "server_groups", "persistent_servers"
			if !forward {
				sourceAction, targetAction = "persistent_servers.convert_to_group", "server_groups.create"
				sourceType, targetType = targetType, sourceType
			}
			events := listAllAuditEvents(t, f.scoped)
			require.Len(t, events, 2)
			// Both events share the request's time, so their order is not
			// defined.
			byAction := map[string]db.AuditEvent{events[0].Action: events[0], events[1].Action: events[1]}
			require.Contains(t, byAction, sourceAction)
			require.Contains(t, byAction, targetAction)
			source, target := byAction[sourceAction], byAction[targetAction]
			require.Equal(t, sourceType, source.ResourceType)
			require.Equal(t, conversionSourceID, source.ResourceID)
			require.Equal(t, pgtype.Text{String: "conversion-source", Valid: true}, source.ResourceName)
			var sourceChanges map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(source.Changes, &sourceChanges))
			require.JSONEq(t, `{"from": null, "to": "`+targetID+`"}`, string(sourceChanges[f.targetColumn()]))
			require.JSONEq(t, `{"from": 42, "to": null}`, string(sourceChanges["max_players"]))
			require.Equal(t, targetType, target.ResourceType)
			require.Equal(t, targetID, target.ResourceID)
			var targetChanges map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(target.Changes, &targetChanges))
			require.JSONEq(t, `{"from": null, "to": 42}`, string(targetChanges["max_players"]))
			for _, event := range events {
				require.Equal(t, "api_key", event.ActorType)
				require.Equal(t, persistentServerAtomicityAPIKeyID, event.ActorID)
				require.NotContains(t, string(event.Changes), "example/server", "images are redacted")
				require.NotContains(t, string(event.Changes), "9007199254740993", "properties are not recorded")
			}
		})
	}
}

func TestServerConversionsRollBackWhenAuditInsertFails(t *testing.T) {
	for _, forward := range []bool{true, false} {
		t.Run(fmt.Sprintf("forward=%t", forward), func(t *testing.T) {
			f := newConversionFixture(t, forward)
			before := f.commonSettings(t, f.sourceTable(), conversionSourceID)
			failNextPersistentAuditInsert(t, f.scoped)
			sub := f.subscribe(t)

			response := f.convert(f.body())

			require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
			require.JSONEq(t, before, f.commonSettings(t, f.sourceTable(), conversionSourceID), "the source must still exist")
			assertDatabaseCount(t, f.database.DB(), "SELECT count(*) FROM "+f.targetTable(), 0)
			requireOnlyCollidingPersistentAuditEvent(t, f.scoped)
			_, err := sub.NextMsg(30 * time.Millisecond)
			require.ErrorIs(t, err, natsgo.ErrTimeout, "a rolled-back conversion publishes nothing")
		})
	}
}
