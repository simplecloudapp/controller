//go:build integration

package queries_test

import (
	"os"
	"strings"
	"testing"

	"controller-v2/internal/testsupport"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

const auditEventsMigration = "../migrations/20261009120000_add_audit_events.sql"

func TestAuditEventsMigrationIsReversible(t *testing.T) {
	ctx := t.Context()
	database, cleanup, err := integrationEnvironment.CloneDatabase(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	migration, err := os.ReadFile(auditEventsMigration)
	require.NoError(t, err)
	up, down, found := strings.Cut(string(migration), "-- migrate:down")
	require.True(t, found)

	_, err = database.DB().Exec(ctx, down)
	require.NoError(t, err)
	var exists bool
	require.NoError(t, database.DB().QueryRow(ctx, `SELECT to_regclass('public.audit_events') IS NOT NULL`).Scan(&exists))
	require.False(t, exists, "down migration must drop the table")

	_, err = database.DB().Exec(ctx, up)
	require.NoError(t, err)
	var indexes []string
	rows, err := database.DB().Query(ctx, `SELECT indexname FROM pg_indexes WHERE tablename = 'audit_events' ORDER BY indexname`)
	require.NoError(t, err)
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		indexes = append(indexes, name)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []string{
		"audit_events_pkey",
		"idx_audit_events_network_occurred_at",
		"idx_audit_events_occurred_at",
	}, indexes)
}

func TestAuditEventsTableEnforcesActorTypeAndNetworkOwnership(t *testing.T) {
	ctx := t.Context()
	err := integrationEnvironment.Transaction(ctx, func(database testsupport.DBTX) error {
		network := mustUUID("10000000-0000-0000-0000-0000000000a1")
		_, err := database.Exec(ctx, `INSERT INTO mc_networks (id, name) VALUES ($1, 'audit-network')`, network)
		require.NoError(t, err)

		insert := `INSERT INTO audit_events
			(id, network_id, occurred_at, actor_type, actor_id, action, resource_type, resource_id)
			VALUES ($1, $2, now(), $3, 'actor', 'server_groups.update', 'server_groups', 'group')`

		for _, actorType := range []string{"user", "api_key"} {
			_, err = database.Exec(ctx, insert, newAuditTestUUID(t), network, actorType)
			require.NoError(t, err, actorType)
		}
		requireAuditSQLState(t, database, "23514", insert, newAuditTestUUID(t), network, "system")

		var requestID string
		var actorName, resourceName pgtype.Text
		var changes []byte
		var clientIP *string
		require.NoError(t, database.QueryRow(ctx, `
			SELECT request_id, actor_name, resource_name, changes, host(client_ip)
			FROM audit_events WHERE network_id = $1 LIMIT 1`, network,
		).Scan(&requestID, &actorName, &resourceName, &changes, &clientIP))
		require.Empty(t, requestID, "request_id defaults to an empty string")
		require.False(t, actorName.Valid)
		require.False(t, resourceName.Valid)
		require.Nil(t, changes)
		require.Nil(t, clientIP)

		_, err = database.Exec(ctx, `DELETE FROM mc_networks WHERE id = $1`, network)
		require.NoError(t, err)
		var remaining int
		require.NoError(t, database.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE network_id = $1`, network).Scan(&remaining))
		require.Equal(t, 2, remaining, "deleting a network keeps its audit events")
		return nil
	})
	require.NoError(t, err)
}

func requireAuditSQLState(t *testing.T, database testsupport.DBTX, code string, sql string, arguments ...any) {
	t.Helper()
	ctx := t.Context()
	_, err := database.Exec(ctx, "SAVEPOINT audit_expected_error")
	require.NoError(t, err)
	_, err = database.Exec(ctx, sql, arguments...)
	var postgresError *pgconn.PgError
	require.ErrorAs(t, err, &postgresError, "expected PostgreSQL error %s", code)
	require.Equal(t, code, postgresError.Code)
	_, err = database.Exec(ctx, "ROLLBACK TO SAVEPOINT audit_expected_error")
	require.NoError(t, err)
}

func newAuditTestUUID(t *testing.T) pgtype.UUID {
	t.Helper()
	return pgtype.UUID{Bytes: uuid.New(), Valid: true}
}
