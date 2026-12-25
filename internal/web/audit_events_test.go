package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/wideevent"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

const auditListNetworkID = "00000000-0000-0000-0000-0000000000c1"

// auditListDBTX serves ListAuditEvents from canned rows and records each call.
type auditListDBTX struct {
	rows     []db.AuditEvent
	queryErr error
	calls    [][]any
}

func (d *auditListDBTX) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected exec")
}

func (d *auditListDBTX) Query(_ context.Context, query string, args ...interface{}) (pgx.Rows, error) {
	if !strings.Contains(query, "FROM audit_events") {
		return nil, errors.New("unexpected query")
	}
	d.calls = append(d.calls, append([]any(nil), args...))
	if d.queryErr != nil {
		return nil, d.queryErr
	}
	return &auditEventRows{rows: d.rows}, nil
}

func (d *auditListDBTX) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return secretStoreRow{scan: func(...any) error { return errors.New("unexpected query row") }}
}

// auditEventRows scans db.AuditEvent values in column order.
type auditEventRows struct {
	rows []db.AuditEvent
	next int
}

func (r *auditEventRows) Close()                                       {}
func (r *auditEventRows) Err() error                                   { return nil }
func (r *auditEventRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *auditEventRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *auditEventRows) Values() ([]any, error)                       { return nil, errors.New("not implemented") }
func (r *auditEventRows) RawValues() [][]byte                          { return nil }
func (r *auditEventRows) Conn() *pgx.Conn                              { return nil }
func (r *auditEventRows) TypeMap() *pgtype.Map                         { return nil }

func (r *auditEventRows) Next() bool {
	if r.next >= len(r.rows) {
		return false
	}
	r.next++
	return true
}

func (r *auditEventRows) Scan(dest ...any) error {
	row := reflect.ValueOf(r.rows[r.next-1])
	if len(dest) != row.NumField() {
		return errors.New("audit event column count mismatch")
	}
	for i, target := range dest {
		reflect.ValueOf(target).Elem().Set(row.Field(i))
	}
	return nil
}

type auditListTokenVerifier struct {
	claims *auth.Claims
}

func (v auditListTokenVerifier) VerifyToken(context.Context, string) (*auth.Claims, error) {
	return v.claims, nil
}

func registeredScopedRoute(t *testing.T, pattern string) scopedRoute {
	t.Helper()
	for _, route := range networkScopedRoutes {
		if route.pattern == pattern {
			return route
		}
	}
	t.Fatalf("route %q is not registered", pattern)
	return scopedRoute{}
}

type auditListCaller struct {
	permissions []auth.Permission
	apiKey      bool
}

// serveAuditList sends a request through the registered route, including
// authentication and the route's permission check.
func serveAuditList(t *testing.T, dbtx *auditListDBTX, caller auditListCaller, rawQuery string) *httptest.ResponseRecorder {
	t.Helper()

	server := &HTTPServer{scopeFactory: networkscope.NewFactory(dbtx, nil)}
	const password = "audit-list-password"
	if caller.apiKey {
		server.networkAuthenticator = auth.NewNetworkCredentialAuthenticator(authenticatedNetworkQueries(t, password), nil, nil)
	} else {
		claims := claimsWithPermissions(auditListNetworkID, caller.permissions)
		claims.ID = "user-1"
		server.networkAuthenticator = auth.NewNetworkCredentialAuthenticator(nil, nil, auditListTokenVerifier{claims: claims})
	}

	event := wideevent.NewHTTPEvent(http.MethodGet, "/v0/audit-events")
	request := httptest.NewRequestWithContext(wideevent.WithEvent(t.Context(), event),
		http.MethodGet, "/v0/audit-events?"+rawQuery, nil)
	request.Header.Set("X-Network-ID", auditListNetworkID)
	if caller.apiKey {
		request.Header.Set(networkCredentialHeaderName, password)
	} else {
		request.Header.Set("Authorization", "Bearer token")
	}
	recorder := httptest.NewRecorder()
	server.networkScoped(registeredScopedRoute(t, "GET /v0/audit-events"))(recorder, request)
	return recorder
}

var auditLogReader = auditListCaller{permissions: []auth.Permission{{Resource: "audit_log", Action: "read"}}}

func auditListRow(t *testing.T, id string, occurredAt time.Time) db.AuditEvent {
	t.Helper()
	clientIP := netip.MustParseAddr("203.0.113.10")
	return db.AuditEvent{
		ID:           mustScanUUID(t, id),
		NetworkID:    mustScanUUID(t, auditListNetworkID),
		OccurredAt:   pgtype.Timestamptz{Time: occurredAt, Valid: true},
		ActorType:    "user",
		ActorID:      "user-1",
		ActorName:    pgtype.Text{String: "alice@example.com", Valid: true},
		Action:       "server_groups.update",
		ResourceType: "server_groups",
		ResourceID:   "group-1",
		ResourceName: pgtype.Text{String: "lobby", Valid: true},
		Changes:      []byte(`{"max_servers": {"from": 2, "to": 4}}`),
		RequestID:    "request-1",
		ClientIp:     &clientIP,
	}
}

func TestListAuditEventsRejectsAPIKeys(t *testing.T) {
	dbtx := &auditListDBTX{}

	response := serveAuditList(t, dbtx, auditListCaller{apiKey: true}, "")

	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	require.JSONEq(t, `{"error": "`+auditLogAPIKeyForbiddenMessage+`"}`, response.Body.String())
	require.Empty(t, dbtx.calls)
}

func TestListAuditEventsRequiresAuditLogRead(t *testing.T) {
	for _, test := range []struct {
		name        string
		permissions []auth.Permission
		wantStatus  int
	}{
		{name: "no permissions", wantStatus: http.StatusForbidden},
		{
			name: "every other resource",
			permissions: []auth.Permission{
				{Resource: "server_groups", Action: "*"},
				{Resource: "networks", Action: "*"},
				{Resource: "secrets", Action: "read"},
			},
			wantStatus: http.StatusForbidden,
		},
		{name: "audit_log write only", permissions: []auth.Permission{{Resource: "audit_log", Action: "write"}}, wantStatus: http.StatusForbidden},
		{name: "explicit audit_log read", permissions: []auth.Permission{{Resource: "audit_log", Action: "read"}}, wantStatus: http.StatusOK},
		{name: "wildcard", permissions: []auth.Permission{{Resource: "*", Action: "*"}}, wantStatus: http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			dbtx := &auditListDBTX{}

			response := serveAuditList(t, dbtx, auditListCaller{permissions: test.permissions}, "")

			require.Equal(t, test.wantStatus, response.Code, response.Body.String())
			if test.wantStatus == http.StatusForbidden {
				require.JSONEq(t, `{"error": "Missing permission: audit_log:read"}`, response.Body.String())
				require.Empty(t, dbtx.calls)
				return
			}
			require.JSONEq(t, `{"events": [], "next_cursor": null}`, response.Body.String())
			require.Len(t, dbtx.calls, 1)
		})
	}
}

func TestListAuditEventsRejectsInvalidParameters(t *testing.T) {
	for _, test := range []struct {
		name      string
		rawQuery  string
		wantError string
	}{
		{name: "garbage cursor", rawQuery: "cursor=garbage", wantError: "cursor is invalid"},
		{name: "zero limit", rawQuery: "limit=0", wantError: "limit must be an integer between 1 and 200"},
		{name: "bad from", rawQuery: "from=yesterday", wantError: "from must be an RFC 3339 timestamp"},
		{name: "empty time range", rawQuery: "from=2026-10-09T00:00:00Z&to=2026-10-08T00:00:00Z", wantError: "from must be before to"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dbtx := &auditListDBTX{}

			response := serveAuditList(t, dbtx, auditLogReader, test.rawQuery)

			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.JSONEq(t, `{"error": "`+test.wantError+`"}`, response.Body.String())
			require.Empty(t, dbtx.calls)
		})
	}
}

func TestListAuditEventsResponseShape(t *testing.T) {
	occurredAt := time.Date(2026, time.October, 9, 12, 30, 0, 123456000, time.UTC)
	full := auditListRow(t, "00000000-0000-0000-0000-000000000001", occurredAt)
	sparse := auditListRow(t, "00000000-0000-0000-0000-000000000002", occurredAt.Add(-time.Second))
	sparse.ActorType, sparse.ActorID, sparse.ActorName = "api_key", "00000000-0000-0000-0000-0000000000b1", pgtype.Text{}
	sparse.Action, sparse.ResourceType, sparse.ResourceID, sparse.ResourceName = "servers.execute", "servers", "server-1", pgtype.Text{}
	sparse.Changes, sparse.RequestID, sparse.ClientIp = nil, "", nil
	dbtx := &auditListDBTX{rows: []db.AuditEvent{full, sparse}}

	response := serveAuditList(t, dbtx, auditLogReader, "")

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.JSONEq(t, `{
		"events": [
			{
				"id": "00000000-0000-0000-0000-000000000001",
				"occurred_at": "2026-10-09T12:30:00.123456Z",
				"actor": {"type": "user", "id": "user-1", "name": "alice@example.com"},
				"action": "server_groups.update",
				"resource": {"type": "server_groups", "id": "group-1", "name": "lobby"},
				"changes": {"max_servers": {"from": 2, "to": 4}},
				"request_id": "request-1"
			},
			{
				"id": "00000000-0000-0000-0000-000000000002",
				"occurred_at": "2026-10-09T12:29:59.123456Z",
				"actor": {"type": "api_key", "id": "00000000-0000-0000-0000-0000000000b1", "name": null},
				"action": "servers.execute",
				"resource": {"type": "servers", "id": "server-1", "name": null},
				"changes": null,
				"request_id": ""
			}
		],
		"next_cursor": null
	}`, response.Body.String())
	require.NotContains(t, response.Body.String(), "203.0.113.10", "the client IP is stored but not exposed")
}

func TestListAuditEventsPassesFiltersToTheScopedQuery(t *testing.T) {
	dbtx := &auditListDBTX{}

	response := serveAuditList(t, dbtx, auditLogReader,
		"from=2026-10-01T00:00:00Z&to=2026-10-09T00:00:00Z&action=server_groups.update"+
			"&resource_type=server_groups&resource_id=group-1&actor_id=user-1&limit=10")

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Len(t, dbtx.calls, 1)
	require.Equal(t, []any{
		mustScanUUID(t, auditListNetworkID),
		pgtype.Timestamptz{},
		pgtype.UUID{},
		pgtype.Timestamptz{Time: time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC), Valid: true},
		pgtype.Timestamptz{Time: time.Date(2026, time.October, 9, 0, 0, 0, 0, time.UTC), Valid: true},
		pgtype.Text{String: "server_groups.update", Valid: true},
		pgtype.Text{String: "server_groups", Valid: true},
		pgtype.Text{String: "group-1", Valid: true},
		pgtype.Text{String: "user-1", Valid: true},
		int32(11),
	}, dbtx.calls[0], "the network is forced and one extra row is fetched")
}

func TestListAuditEventsPages(t *testing.T) {
	base := time.Date(2026, time.October, 9, 12, 0, 0, 123456000, time.UTC)
	first := auditListRow(t, "00000000-0000-0000-0000-000000000003", base)
	second := auditListRow(t, "00000000-0000-0000-0000-000000000002", base)
	third := auditListRow(t, "00000000-0000-0000-0000-000000000001", base.Add(-time.Minute))

	// The extra row tells the handler another page follows.
	dbtx := &auditListDBTX{rows: []db.AuditEvent{first, second, third}}
	response := serveAuditList(t, dbtx, auditLogReader, "limit=2")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var page models.ListAuditEventsResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &page))
	require.Len(t, page.Events, 2)
	require.Equal(t, second.ID.String(), page.Events[1].ID)
	require.NotNil(t, page.NextCursor)
	require.Equal(t, int32(3), dbtx.calls[0][9])

	cursor, err := audit.DecodeCursor(*page.NextCursor)
	require.NoError(t, err)
	require.True(t, base.Equal(cursor.OccurredAt))
	require.Equal(t, uuid.UUID(second.ID.Bytes), cursor.ID)

	// The cursor resumes strictly after the last returned row.
	dbtx = &auditListDBTX{rows: []db.AuditEvent{third}}
	response = serveAuditList(t, dbtx, auditLogReader, "limit=2&cursor="+*page.NextCursor)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &page))
	require.Len(t, page.Events, 1)
	require.Nil(t, page.NextCursor, "the last page has no cursor")
	require.Equal(t, pgtype.Timestamptz{Time: cursor.OccurredAt, Valid: true}, dbtx.calls[0][1])
	require.Equal(t, second.ID, dbtx.calls[0][2])
}

func TestListAuditEventsQueryFailure(t *testing.T) {
	dbtx := &auditListDBTX{queryErr: errors.New("database unavailable")}

	response := serveAuditList(t, dbtx, auditLogReader, "")

	require.Equal(t, http.StatusInternalServerError, response.Code)
	require.JSONEq(t, `{"error": "Failed to list audit events"}`, response.Body.String())
}
