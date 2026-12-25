package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/clock"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/wideevent"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

const (
	auditTestNetworkID = "00000000-0000-0000-0000-0000000000a1"
	auditTestEventID   = "0192a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	auditTestAPIKeyID  = "00000000-0000-0000-0000-0000000000b1"
)

var auditTestTime = time.Date(2026, time.October, 9, 12, 30, 0, 123456000, time.UTC)

type auditIDGenerator struct {
	sequenceIDGenerator
	id  string
	err error
}

func (g *auditIDGenerator) UUIDv7() (string, error) {
	return g.id, g.err
}

// auditRecorderDBTX records the API key name lookup and the event insert.
type auditRecorderDBTX struct {
	keyName   pgtype.Text
	lookupErr error
	insertErr error

	lookupArgs []any
	insertArgs []any
}

func (d *auditRecorderDBTX) Exec(_ context.Context, query string, args ...interface{}) (pgconn.CommandTag, error) {
	if !strings.Contains(query, "INSERT INTO audit_events") {
		return pgconn.CommandTag{}, errors.New("unexpected exec")
	}
	d.insertArgs = append([]any(nil), args...)
	if d.insertErr != nil {
		return pgconn.CommandTag{}, d.insertErr
	}
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func (d *auditRecorderDBTX) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (d *auditRecorderDBTX) QueryRow(_ context.Context, query string, args ...interface{}) pgx.Row {
	if !strings.Contains(query, "FROM mc_network_passwords") {
		return secretStoreRow{scan: func(...any) error { return errors.New("unexpected query row") }}
	}
	d.lookupArgs = append([]any(nil), args...)
	return secretStoreRow{scan: func(dest ...any) error {
		if d.lookupErr != nil {
			return d.lookupErr
		}
		*dest[0].(*pgtype.Text) = d.keyName
		return nil
	}}
}

func newAuditRecorderRequest(t *testing.T, dbtx *auditRecorderDBTX, authResult AuthResult) (*HTTPNetworkScopedRequest, dbscope.NetworkQueries) {
	t.Helper()
	scope, err := networkscope.NewFactory(dbtx, nil).ForNetwork(auditTestNetworkID)
	require.NoError(t, err)
	clientIP := netip.MustParseAddr("203.0.113.10")
	return &HTTPNetworkScopedRequest{
		networkID:   auditTestNetworkID,
		scope:       scope,
		queries:     scope.Queries(),
		authResult:  authResult,
		clock:       clock.NewFixed(auditTestTime),
		idGenerator: &auditIDGenerator{id: auditTestEventID},
		requestID:   "request-1",
		clientIP:    &clientIP,
	}, scope.Queries()
}

func auditTestDraft() audit.Draft {
	return audit.Draft{
		Action:   audit.ActionServerGroupsUpdate,
		Resource: audit.Resource{ID: "group-1", Name: "lobby"},
		Before:   audit.Fields{"max_servers": 2},
		After:    audit.Fields{"max_servers": 4},
		Fields:   audit.FieldSpec{"max_servers": audit.Record},
	}
}

func TestRecordAuditEventFillsUserEvent(t *testing.T) {
	dbtx := &auditRecorderDBTX{}
	scoped, queries := newAuditRecorderRequest(t, dbtx, AuthResult{
		UserID:     "user-1",
		AuthMethod: "jwt",
		Claims:     &auth.Claims{ID: "user-1", Email: "alice@example.com", Name: "Alice"},
	})

	err := scoped.recordAuditEvent(t.Context(), queries, auditTestDraft())

	require.NoError(t, err)
	require.Nil(t, dbtx.lookupArgs, "a user actor needs no lookup")
	require.Len(t, dbtx.insertArgs, 13)
	clientIP := netip.MustParseAddr("203.0.113.10")
	require.Equal(t, []any{
		mustScanUUID(t, auditTestEventID),
		mustScanUUID(t, auditTestNetworkID),
		pgtype.Timestamptz{Time: auditTestTime, Valid: true},
		"user",
		"user-1",
		pgtype.Text{String: "alice@example.com", Valid: true},
		"server_groups.update",
		"server_groups",
		"group-1",
		pgtype.Text{String: "lobby", Valid: true},
		dbtx.insertArgs[10],
		"request-1",
		&clientIP,
	}, dbtx.insertArgs)
	require.JSONEq(t, `{"max_servers": {"from": 2, "to": 4}}`, string(dbtx.insertArgs[10].([]byte)))
}

func TestRecordAuditEventResolvesAPIKeyName(t *testing.T) {
	for _, test := range []struct {
		name      string
		keyName   pgtype.Text
		lookupErr error
		wantName  pgtype.Text
	}{
		{name: "named key", keyName: pgtype.Text{String: "CI deploy", Valid: true}, wantName: pgtype.Text{String: "CI deploy", Valid: true}},
		{name: "unnamed key", keyName: pgtype.Text{}, wantName: pgtype.Text{}},
		{name: "key deleted since authentication", lookupErr: pgx.ErrNoRows, wantName: pgtype.Text{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dbtx := &auditRecorderDBTX{keyName: test.keyName, lookupErr: test.lookupErr}
			scoped, queries := newAuditRecorderRequest(t, dbtx, AuthResult{
				APIKeyID:     auditTestAPIKeyID,
				AuthMethod:   "password",
				IsFullAccess: true,
			})

			err := scoped.recordAuditEvent(t.Context(), queries, auditTestDraft())

			require.NoError(t, err)
			require.Equal(t, []any{mustScanUUID(t, auditTestAPIKeyID), mustScanUUID(t, auditTestNetworkID)}, dbtx.lookupArgs,
				"the lookup is scoped to the request's network")
			require.Equal(t, "api_key", dbtx.insertArgs[3])
			require.Equal(t, auditTestAPIKeyID, dbtx.insertArgs[4])
			require.Equal(t, test.wantName, dbtx.insertArgs[5])
		})
	}
}

func TestRecordAuditEventFailsWithoutWriting(t *testing.T) {
	lookupFailure := errors.New("connection reset")
	for _, test := range []struct {
		name        string
		authResult  AuthResult
		dbtx        auditRecorderDBTX
		idGenerator IDGenerator
		draft       func(*audit.Draft)
		wantErr     error
		wantText    string
	}{
		{
			name:     "no claims and no API key",
			wantErr:  audit.ErrUnknownActor,
			wantText: "record audit event",
		},
		{
			name:       "claims without a user ID",
			authResult: AuthResult{AuthMethod: "jwt", Claims: &auth.Claims{Email: "alice@example.com"}},
			wantErr:    audit.ErrUnknownActor,
		},
		{
			name:       "password authentication without a key ID",
			authResult: AuthResult{AuthMethod: "password", IsFullAccess: true},
			wantErr:    audit.ErrUnknownActor,
		},
		{
			name:       "API key ID is not a UUID",
			authResult: AuthResult{AuthMethod: "password", IsFullAccess: true, APIKeyID: "1"},
			wantErr:    audit.ErrUnknownActor,
		},
		{
			name:       "API key name lookup fails",
			authResult: AuthResult{AuthMethod: "password", IsFullAccess: true, APIKeyID: auditTestAPIKeyID},
			dbtx:       auditRecorderDBTX{lookupErr: lookupFailure},
			wantErr:    lookupFailure,
		},
		{
			name:        "ID generation fails",
			authResult:  AuthResult{AuthMethod: "jwt", Claims: &auth.Claims{ID: "user-1"}},
			idGenerator: &auditIDGenerator{err: errors.New("entropy unavailable")},
			wantText:    "generate audit event ID",
		},
		{
			name:       "invalid draft",
			authResult: AuthResult{AuthMethod: "jwt", Claims: &auth.Claims{ID: "user-1"}},
			draft:      func(d *audit.Draft) { d.Resource.ID = "" },
			wantText:   "needs a resource ID",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			dbtx := test.dbtx
			scoped, queries := newAuditRecorderRequest(t, &dbtx, test.authResult)
			if test.idGenerator != nil {
				scoped.idGenerator = test.idGenerator
			}
			draft := auditTestDraft()
			if test.draft != nil {
				test.draft(&draft)
			}

			err := scoped.recordAuditEvent(t.Context(), queries, draft)

			require.ErrorIs(t, err, errAuditRecordFailed)
			if test.wantErr != nil {
				// The error is opaque, so the cause shows only in its message.
				require.Contains(t, err.Error(), test.wantErr.Error())
			}
			require.Contains(t, err.Error(), test.wantText)
			require.Nil(t, dbtx.insertArgs, "no event is written")
		})
	}
}

func TestRequestAuditOrigin(t *testing.T) {
	for _, test := range []struct {
		name          string
		cloudflareIP  string
		remoteAddr    string
		withEvent     bool
		wantRequestID string
		wantIP        string
	}{
		{name: "socket address", remoteAddr: "192.0.2.1:4000", withEvent: true, wantRequestID: "request-1", wantIP: "192.0.2.1"},
		{name: "cloudflare header wins", cloudflareIP: "2001:db8::1", remoteAddr: "192.0.2.1:4000", withEvent: true, wantRequestID: "request-1", wantIP: "2001:db8::1"},
		{name: "unresolvable IP is unknown", cloudflareIP: "not-an-ip", remoteAddr: "192.0.2.1:4000"},
		{name: "no wide event", remoteAddr: "192.0.2.1:4000", wantIP: "192.0.2.1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/v0/server-groups", nil)
			request.RemoteAddr = test.remoteAddr
			if test.cloudflareIP != "" {
				request.Header.Set("CF-Connecting-IP", test.cloudflareIP)
			}
			if test.withEvent {
				event := wideevent.NewHTTPEvent(http.MethodPut, "/v0/server-groups")
				event.RequestID = "request-1"
				request = request.WithContext(wideevent.WithEvent(request.Context(), event))
			}

			requestID, clientIP := requestAuditOrigin(request)

			require.Equal(t, test.wantRequestID, requestID)
			if test.wantIP == "" {
				require.Nil(t, clientIP)
				return
			}
			require.NotNil(t, clientIP)
			require.Equal(t, test.wantIP, clientIP.String())
		})
	}
}
