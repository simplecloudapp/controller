//go:build integration

package web

import (
	"errors"
	"net/netip"
	"testing"
	"time"

	"controller-v2/internal/audit"
	"controller-v2/internal/auth"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/idgen"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

const (
	auditIntegrationNetworkID = "74000000-0000-0000-0000-000000000001"
	auditIntegrationKeyID     = "74000000-0000-0000-0000-000000000002"
)

var auditIntegrationTime = time.Date(2032, time.January, 2, 3, 4, 5, 123456000, time.UTC)

func newAuditIntegrationRequest(t *testing.T, authResult AuthResult) (*HTTPNetworkScopedRequest, *testsupport.Database) {
	t.Helper()

	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, cleanup())
	})
	_, err = database.DB().Exec(t.Context(),
		`INSERT INTO mc_networks (id, name) VALUES ($1, 'audit-integration')`, auditIntegrationNetworkID)
	require.NoError(t, err)
	_, err = database.DB().Exec(t.Context(),
		`INSERT INTO mc_network_passwords (id, mc_network_id, password_hash, name)
		 VALUES ($1, $2, 'hash', 'CI deploy')`, auditIntegrationKeyID, auditIntegrationNetworkID)
	require.NoError(t, err)

	scope, err := networkscope.NewFactory(database.Pool(), nil).ForNetwork(auditIntegrationNetworkID)
	require.NoError(t, err)
	clientIP := netip.MustParseAddr("203.0.113.10")
	return &HTTPNetworkScopedRequest{
		networkID:   auditIntegrationNetworkID,
		scope:       scope,
		queries:     scope.Queries(),
		txBeginner:  database.Pool(),
		authResult:  authResult,
		clock:       clock.NewFixed(auditIntegrationTime),
		idGenerator: idgen.NewCrypto(),
		requestID:   "request-1",
		clientIP:    &clientIP,
	}, database
}

func auditIntegrationDraft() audit.Draft {
	return audit.Draft{
		Action:   audit.ActionSecretsUpdate,
		Resource: audit.Resource{ID: "DATABASE_PASSWORD", Name: "DATABASE_PASSWORD"},
		Before:   audit.Fields{"value": "old"},
		After:    audit.Fields{"value": "new"},
		Fields:   audit.FieldSpec{"value": audit.Redact},
	}
}

func listAllAuditEvents(t *testing.T, scoped *HTTPNetworkScopedRequest) []db.AuditEvent {
	t.Helper()
	events, err := scoped.queries.ListAuditEvents(t.Context(), db.ListAuditEventsParams{PageLimit: 100})
	require.NoError(t, err)
	return events
}

func TestRecordAuditEventCommitsWithTheTransaction(t *testing.T) {
	scoped, _ := newAuditIntegrationRequest(t, AuthResult{
		APIKeyID:     auditIntegrationKeyID,
		AuthMethod:   "password",
		IsFullAccess: true,
	})

	err := scoped.withNetworkTransaction(t.Context(), func(queries dbscope.NetworkQueries) error {
		return scoped.recordAuditEvent(t.Context(), queries, auditIntegrationDraft())
	})
	require.NoError(t, err)

	events := listAllAuditEvents(t, scoped)
	require.Len(t, events, 1)
	stored := events[0]
	require.True(t, stored.ID.Valid)
	require.Equal(t, mustScanUUID(t, auditIntegrationNetworkID), stored.NetworkID)
	require.True(t, auditIntegrationTime.Equal(stored.OccurredAt.Time))
	require.Equal(t, "api_key", stored.ActorType)
	require.Equal(t, auditIntegrationKeyID, stored.ActorID)
	require.Equal(t, pgtype.Text{String: "CI deploy", Valid: true}, stored.ActorName)
	require.Equal(t, "secrets.update", stored.Action)
	require.Equal(t, "secrets", stored.ResourceType)
	require.Equal(t, "DATABASE_PASSWORD", stored.ResourceID)
	require.JSONEq(t, `{"value": {"changed": true}}`, string(stored.Changes))
	require.Equal(t, "request-1", stored.RequestID)
	require.NotNil(t, stored.ClientIp)
	require.Equal(t, "203.0.113.10", stored.ClientIp.String())
}

func TestRecordAuditEventRollsBackWithTheTransaction(t *testing.T) {
	scoped, _ := newAuditIntegrationRequest(t, AuthResult{
		AuthMethod: "jwt",
		Claims:     &auth.Claims{ID: "user-1", Email: "alice@example.com"},
	})
	changeFailed := errors.New("change failed")

	err := scoped.withNetworkTransaction(t.Context(), func(queries dbscope.NetworkQueries) error {
		if err := scoped.recordAuditEvent(t.Context(), queries, auditIntegrationDraft()); err != nil {
			return err
		}
		return changeFailed
	})

	require.ErrorIs(t, err, changeFailed)
	require.Empty(t, listAllAuditEvents(t, scoped), "the event rolls back with the change it describes")
}

func TestRecordAuditEventFailureAbortsTheTransaction(t *testing.T) {
	scoped, database := newAuditIntegrationRequest(t, AuthResult{AuthMethod: "jwt"})

	err := scoped.withNetworkTransaction(t.Context(), func(queries dbscope.NetworkQueries) error {
		if _, err := queries.CreateNetworkEnvironmentVariable(t.Context(), "ROLLED_BACK", "encrypted"); err != nil {
			return err
		}
		return scoped.recordAuditEvent(t.Context(), queries, auditIntegrationDraft())
	})

	require.ErrorIs(t, err, errAuditRecordFailed)
	require.ErrorContains(t, err, audit.ErrUnknownActor.Error())
	var variables int
	require.NoError(t, database.DB().QueryRow(t.Context(),
		`SELECT count(*) FROM network_environment_variables WHERE variable_key = 'ROLLED_BACK'`).Scan(&variables))
	require.Zero(t, variables, "a change whose audit event cannot be recorded does not commit")
	require.Empty(t, listAllAuditEvents(t, scoped))
}
