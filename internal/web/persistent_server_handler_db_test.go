package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/auth"
	"controller-v2/internal/cache"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

const (
	persistentTestServerID     = "00000000-0000-0000-0000-0000000000f1"
	persistentTestServerhostID = "00000000-0000-0000-0000-0000000000f2"
	persistentTestQuery        = "persistent_server_id=" + persistentTestServerID
)

// persistentTestServer returns a stored image-sourced persistent server with
// every config field set. Its properties and image hold values that must
// never reach an audit event.
func persistentTestServer(t *testing.T) db.PersistentServer {
	t.Helper()
	return db.PersistentServer{
		ID:              mustScanUUID(t, persistentTestServerID),
		McNetworkID:     mustScanUUID(t, auditTestNetworkID),
		Name:            "survival",
		Type:            "SERVER",
		MinMemory:       512,
		MaxMemory:       1024,
		MaxPlayers:      20,
		Priority:        3,
		Tags:            []string{"main"},
		Properties:      []byte(`{"token": "` + auditTestSecretProperty + `", "nested": {"a": 1}}`),
		ServerhostID:    mustScanUUID(t, persistentTestServerhostID),
		WorkflowsConfig: []byte(`{"when":{"start":["prepare"],"stop":[]},"manual":["backup"]}`),
		SourceType:      "image",
		Image:           pgtype.Text{String: auditTestSecretImage, Valid: true},
		Active:          true,
	}
}

// persistentServerHandlerDB fakes the queries the persistent server handlers
// run. It is its own transaction, so log shows every statement by its sqlc
// query name in order, together with Begin, Commit, and Rollback.
type persistentServerHandlerDB struct {
	pgx.Tx
	t *testing.T

	// server is the stored row that unlocked lookups return.
	server db.PersistentServer
	// locked is the row that FOR UPDATE lookups return. It differs from
	// server when another write commits between the two reads.
	locked db.PersistentServer
	// written is the row that INSERT and UPDATE ... RETURNING return.
	written db.PersistentServer
	// instances are the persistent server's running servers.
	instances []db.ListServersWithFiltersRow
	// group is the stored server group a conversion starts from, and
	// writtenGroup the one a conversion creates.
	group        db.ServerGroup
	writtenGroup db.ServerGroup
	auditErr     error

	log               []string
	audits            []db.InsertAuditEventParams
	storedProperties  [][]byte
	deletedServerRows int64
}

func newPersistentServerHandlerDB(t *testing.T) *persistentServerHandlerDB {
	t.Helper()
	server := persistentTestServer(t)
	return &persistentServerHandlerDB{t: t, server: server, locked: server, written: server, deletedServerRows: 1}
}

// request returns a scoped request on d for a JWT user with full permissions.
func (d *persistentServerHandlerDB) request() *HTTPNetworkScopedRequest {
	d.t.Helper()
	scope, err := networkscope.NewFactory(d, nil).ForNetwork(auditTestNetworkID)
	require.NoError(d.t, err)
	claims := claimsWithPermissions(auditTestNetworkID, []auth.Permission{{Resource: string(auth.ResourceAll), Action: string(auth.ActionAll)}})
	claims.ID = "user-1"
	claims.Email = "alice@example.com"
	store := cache.NewMemoryStore(time.Minute, 20)
	d.t.Cleanup(func() { require.NoError(d.t, store.Close()) })
	return &HTTPNetworkScopedRequest{
		networkID:    auditTestNetworkID,
		scope:        scope,
		queries:      scope.Queries(),
		txBeginner:   d,
		publisher:    events.NewEventPublisher(nil, nil, nil),
		metricsStore: cache.NewMetricsStore(store, time.Minute),
		authResult:   AuthResult{UserID: "user-1", AuthMethod: "jwt", Claims: claims},
		clock:        clock.NewFixed(auditTestTime),
		idGenerator:  &auditIDGenerator{id: auditTestEventID},
		requestID:    "request-1",
	}
}

func (d *persistentServerHandlerDB) Begin(context.Context) (pgx.Tx, error) {
	d.log = append(d.log, "Begin")
	return d, nil
}

func (d *persistentServerHandlerDB) Commit(context.Context) error {
	d.log = append(d.log, "Commit")
	return nil
}

func (d *persistentServerHandlerDB) Rollback(context.Context) error {
	d.log = append(d.log, "Rollback")
	return nil
}

func (d *persistentServerHandlerDB) logQuery(query string) string {
	match := sqlcQueryName.FindStringSubmatch(query)
	if match == nil {
		d.t.Errorf("query without a sqlc name: %s", query)
		return ""
	}
	d.log = append(d.log, match[1])
	return match[1]
}

func (d *persistentServerHandlerDB) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	switch name := d.logQuery(query); name {
	case "InsertAuditEvent":
		var params db.InsertAuditEventParams
		setFieldsFromArgs(d.t, &params, args)
		d.audits = append(d.audits, params)
		return pgconn.NewCommandTag("INSERT 0 1"), d.auditErr
	case "UpdatePersistentServerPropertiesByNetwork":
		var params db.UpdatePersistentServerPropertiesByNetworkParams
		setFieldsFromArgs(d.t, &params, args)
		d.storedProperties = append(d.storedProperties, params.Properties)
		return pgconn.NewCommandTag("UPDATE 1"), nil
	case "DeletePersistentServerByNetwork":
		return pgconn.NewCommandTag(fmt.Sprintf("DELETE %d", d.deletedServerRows)), nil
	case "MoveGroupToPersistentPlugins", "MoveGroupToPersistentCollections",
		"MovePersistentToGroupPlugins", "MovePersistentToGroupCollections", "DeleteServerGroupByNetwork":
		return pgconn.NewCommandTag("UPDATE 1"), nil
	default:
		d.t.Errorf("unexpected exec %s", name)
		return pgconn.CommandTag{}, fmt.Errorf("unexpected exec %s", name)
	}
}

func (d *persistentServerHandlerDB) Query(_ context.Context, query string, _ ...any) (pgx.Rows, error) {
	switch name := d.logQuery(query); name {
	case "GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetwork", "ListActiveServersForPersistentServerPlayerCount",
		"GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork":
		return &reflectRows{}, nil
	case "ListServersWithFilters":
		values := make([]any, len(d.instances))
		for i, instance := range d.instances {
			values[i] = instance
		}
		return &reflectRows{values: values}, nil
	default:
		d.t.Errorf("unexpected query %s", name)
		return nil, fmt.Errorf("unexpected query %s", name)
	}
}

func (d *persistentServerHandlerDB) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	if strings.Contains(query, "-- name: GetNetworkPasswordName ") {
		return reflectRow{err: errors.New("the tests use a JWT user")}
	}
	switch name := d.logQuery(query); name {
	case "GetPersistentServerByUniqueIdAndNetwork":
		return reflectRow{value: d.server}
	case "GetPersistentServerByUniqueIdAndNetworkForUpdate":
		return reflectRow{value: d.locked}
	case "GetPersistentServerByName":
		return reflectRow{err: pgx.ErrNoRows}
	case "CreatePersistentServer", "UpdatePersistentServerByNetwork", "PatchPersistentServerByNetwork":
		return reflectRow{value: d.written}
	case "GetServerGroupForConversion":
		return reflectRow{value: d.group}
	case "GetGroupConversionBlockers":
		return reflectRow{value: db.GetGroupConversionBlockersRow{}}
	case "HasPersistentConversionServers":
		return reflectRow{value: false}
	case "GetServerGroupByNetworkAndName":
		return reflectRow{err: pgx.ErrNoRows}
	case "CreateServerGroup":
		return reflectRow{value: d.writtenGroup}
	case "GetServerhostByIDAndNetwork":
		return reflectRow{value: db.Serverhost{ID: d.server.ServerhostID, McNetworkID: d.server.McNetworkID, HostName: "host-a"}}
	default:
		d.t.Errorf("unexpected query row %s", name)
		return reflectRow{err: fmt.Errorf("unexpected query row %s", name)}
	}
}

type persistentServerHandlerCall struct {
	handler func(*HTTPNetworkScopedRequest, http.ResponseWriter, *http.Request)
	method  string
	query   string
	body    string
}

func (c persistentServerHandlerCall) serve(t *testing.T, s *HTTPNetworkScopedRequest) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), c.method, "/v0/persistent-servers?"+c.query, strings.NewReader(c.body))
	c.handler(s, recorder, request)
	return recorder
}

// requirePersistentAuditChangedFields checks that changes holds exactly the fields want.
func requirePersistentAuditChangedFields(t *testing.T, changes json.RawMessage, want []string) {
	t.Helper()
	var decoded map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(changes, &decoded))
	require.ElementsMatch(t, want, slices.Collect(maps.Keys(decoded)))
}

// transactionLog returns log without the lookups for request validation,
// event configs, and player counts, which the audit tests do not check.
func (d *persistentServerHandlerDB) transactionLog() []string {
	return slices.DeleteFunc(slices.Clone(d.log), func(name string) bool {
		return persistentServerSupportQueries[name]
	})
}

var persistentServerSupportQueries = map[string]bool{
	"GetPersistentServerByUniqueIdAndNetwork":                           true,
	"GetServerhostByIDAndNetwork":                                       true,
	"GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetwork": true,
	"ListActiveServersForPersistentServerPlayerCount":                   true,
	"GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork":      true,
}
