//go:build integration

package dbscope

import (
	"context"
	"testing"
	"time"

	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

// TestServerhostSecretLockLookupsBlockConcurrentWrites checks that the locking
// lookups audited writes use to read a row's values hold the row until their
// transaction ends, so a concurrent write cannot change it between the read
// and the audited write.
func TestServerhostSecretLockLookupsBlockConcurrentWrites(t *testing.T) {
	database := serverhostSecretLockDatabase(t)
	networkID := fixtureUUID(t, 4001)
	hostID := fixtureUUID(t, 4002)
	seed := NewNetworkQueries(database.Pool(), networkID)
	_, err := database.Pool().Exec(t.Context(), `INSERT INTO mc_networks (id, name) VALUES ($1, 'lock-network')`, networkID)
	require.NoError(t, err, "seed network")
	_, err = database.Pool().Exec(t.Context(), `INSERT INTO serverhosts
		(id, mc_network_id, host_name, maximum_memory, serverhost_gateway_slug)
		VALUES ($1, $2, 'lock-host', 8192, 'lock-host')`, hostID, networkID)
	require.NoError(t, err, "seed serverhost")
	_, err = seed.CreateNetworkSecret(t.Context(), "LOCK_KEY", "old-ciphertext")
	require.NoError(t, err, "seed secret")
	_, err = seed.CreateNetworkEnvironmentVariable(t.Context(), "LOCK_KEY", "old-ciphertext")
	require.NoError(t, err, "seed environment variable")

	for _, test := range []struct {
		name  string
		lock  func(context.Context, NetworkQueries) error
		write func(context.Context, NetworkQueries) error
	}{
		{
			name: "serverhost",
			lock: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.GetServerhostForUpdate(ctx, hostID)
				return err
			},
			write: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.DeactivateServerhost(ctx, hostID)
				return err
			},
		},
		{
			name: "secret",
			lock: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.GetNetworkSecretForUpdate(ctx, "LOCK_KEY")
				return err
			},
			write: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.UpdateNetworkSecret(ctx, "LOCK_KEY", "new-ciphertext")
				return err
			},
		},
		{
			name: "environment variable",
			lock: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.GetNetworkEnvironmentVariableForUpdate(ctx, "LOCK_KEY")
				return err
			},
			write: func(ctx context.Context, queries NetworkQueries) error {
				_, err := queries.UpdateNetworkEnvironmentVariable(ctx, "LOCK_KEY", "new-ciphertext")
				return err
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			serverhostSecretLockRequireBlocks(t, database, networkID, test.lock, test.write)
		})
	}
}

// serverhostSecretLockDatabase returns a cloned database, so rows can be
// committed and seen by more than one connection.
func serverhostSecretLockDatabase(t *testing.T) *testsupport.Database {
	t.Helper()
	database, cleanup, err := integrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err, "clone database")
	t.Cleanup(func() { require.NoError(t, cleanup(), "drop cloned database") })
	return database
}

// serverhostSecretLockRequireBlocks runs lock in one transaction and checks
// that write, run on another connection, waits for that transaction and then
// succeeds once it ends.
func serverhostSecretLockRequireBlocks(
	t *testing.T,
	database *testsupport.Database,
	networkID pgtype.UUID,
	lock, write func(context.Context, NetworkQueries) error,
) {
	t.Helper()
	holder, err := database.Pool().Begin(t.Context())
	require.NoError(t, err, "begin lock holder")
	t.Cleanup(func() { _ = rollbackLockTransaction(holder) })
	require.NoError(t, lock(t.Context(), NewNetworkQueries(holder, networkID)), "take the row lock")

	written := make(chan error, 1)
	go func() { written <- write(t.Context(), NewNetworkQueries(database.Pool(), networkID)) }()

	holderPID := holder.Conn().PgConn().PID()
	deadline := time.After(5 * time.Second)
	for blocked := false; !blocked; {
		select {
		case err := <-written:
			t.Fatalf("the write did not wait for the row lock (err: %v)", err)
		case <-deadline:
			t.Fatal("the write never waited for the row lock")
		case <-time.After(10 * time.Millisecond):
		}
		var waiters int
		require.NoError(t, database.Pool().QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND $1 = ANY(pg_blocking_pids(pid))`,
			holderPID).Scan(&waiters))
		blocked = waiters > 0
	}

	rollbackTransaction(t, holder)
	select {
	case err := <-written:
		require.NoError(t, err, "the write proceeds once the lock is released")
	case <-time.After(5 * time.Second):
		t.Fatal("the write did not finish after the lock was released")
	}
}
