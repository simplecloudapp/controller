//go:build integration

package web

import (
	"context"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// networkRowLockFixture is a seeded network in its own database, with an
// API key, and a first connection holding a transaction on it.
type networkRowLockFixture struct {
	pool      *pgxpool.Pool
	networkID pgtype.UUID
	keyID     pgtype.UUID
	queries   dbscope.NetworkQueries
	first     dbscope.NetworkQueries
	firstTx   pgx.Tx
}

func newNetworkRowLockFixture(t *testing.T) networkRowLockFixture {
	t.Helper()
	database, cleanup, err := webIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	pool := database.Pool()
	ctx := t.Context()

	fixture, err := seedPatchTimestampFixture(ctx, pool)
	require.NoError(t, err)
	keyID := mustPatchUUID(networkAuditIntegrationKeyID)
	_, err = pool.Exec(ctx, `INSERT INTO mc_network_passwords (id, mc_network_id, password_hash, name)
		VALUES ($1, $2, 'hash', $3)`, keyID, fixture.networkID, networkAuditIntegrationKeyName)
	require.NoError(t, err)

	scope, err := networkscope.NewFactory(pool, nil).ForNetworkUUID(fixture.networkID)
	require.NoError(t, err)
	firstTx, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = firstTx.Rollback(context.WithoutCancel(ctx)) })
	return networkRowLockFixture{
		pool:      pool,
		networkID: fixture.networkID,
		keyID:     keyID,
		queries:   scope.Queries(),
		first:     scope.Queries().WithExecutor(firstTx),
		firstTx:   firstTx,
	}
}

// networkRowLockSecondResult is what the second connection's transaction
// returned.
type networkRowLockSecondResult[T any] struct {
	value T
	err   error
}

// startNetworkRowLockSecond runs run in a transaction on a second connection
// and commits it. The result arrives on the returned channel.
func startNetworkRowLockSecond[T any](t *testing.T, f networkRowLockFixture, run func(dbscope.NetworkQueries, pgx.Tx) (T, error)) <-chan networkRowLockSecondResult[T] {
	t.Helper()
	ctx := t.Context()
	result := make(chan networkRowLockSecondResult[T], 1)
	go func() {
		tx, err := f.pool.Begin(ctx)
		if err != nil {
			result <- networkRowLockSecondResult[T]{err: err}
			return
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		value, err := run(f.queries.WithExecutor(tx), tx)
		if err == nil {
			err = tx.Commit(ctx)
		}
		result <- networkRowLockSecondResult[T]{value: value, err: err}
	}()
	return result
}

func awaitNetworkRowLockSecond[T any](t *testing.T, result <-chan networkRowLockSecondResult[T]) networkRowLockSecondResult[T] {
	t.Helper()
	select {
	case r := <-result:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("the second connection did not finish after the first committed")
		return networkRowLockSecondResult[T]{}
	}
}

// insertNetworkRowLockPlugin inserts a plugin, a row referencing the network,
// whose foreign key check takes a key share lock on the network row.
func insertNetworkRowLockPlugin(t *testing.T, tx pgx.Tx, networkID pgtype.UUID) error {
	_, err := tx.Exec(t.Context(), `INSERT INTO plugins (id, mc_network_id, name, source_type, source_value)
		VALUES (gen_random_uuid(), $1, 'LuckPerms-' || gen_random_uuid(), 'URL', 'https://example.com/lp.jar')`, networkID)
	return err
}

// TestNetworkDeleteLockBlocksNewRowsReferencingTheNetwork checks the lock a
// network delete takes before its second sweep: a writer inserting a row of
// the network must wait for it, so the sweep cannot miss the row.
func TestNetworkDeleteLockBlocksNewRowsReferencingTheNetwork(t *testing.T) {
	f := newNetworkRowLockFixture(t)
	_, err := f.first.GetNetworkForUpdate(t.Context())
	require.NoError(t, err)

	inserted := startNetworkRowLockSecond(t, f, func(_ dbscope.NetworkQueries, tx pgx.Tx) (struct{}, error) {
		return struct{}{}, insertNetworkRowLockPlugin(t, tx, f.networkID)
	})
	waitForLockWaiter(t, f.pool)

	require.NoError(t, f.firstTx.Commit(t.Context()))
	require.NoError(t, awaitNetworkRowLockSecond(t, inserted).err)
}

// TestNetworkRenameLockSerializesRenames checks the lock a network rename
// takes: a second rename waits for the first and reads its committed name as
// the name before, while rows referencing the network can still be added.
func TestNetworkRenameLockSerializesRenames(t *testing.T) {
	f := newNetworkRowLockFixture(t)
	ctx := t.Context()
	_, err := f.first.GetNetworkForNoKeyUpdate(ctx)
	require.NoError(t, err)

	writer, err := f.pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = writer.Rollback(context.WithoutCancel(ctx)) })
	_, err = writer.Exec(ctx, `SET LOCAL lock_timeout = '2s'`)
	require.NoError(t, err)
	require.NoError(t, insertNetworkRowLockPlugin(t, writer, f.networkID), "a rename must not block rows referencing the network")
	require.NoError(t, writer.Commit(ctx))

	_, err = f.first.RenameNetwork(ctx, "first-rename", pgtype.Text{})
	require.NoError(t, err)
	before := startNetworkRowLockSecond(t, f, func(q dbscope.NetworkQueries, _ pgx.Tx) (string, error) {
		network, err := q.GetNetworkForNoKeyUpdate(ctx)
		return network.Name, err
	})
	waitForLockWaiter(t, f.pool)

	require.NoError(t, f.firstTx.Commit(ctx))
	second := awaitNetworkRowLockSecond(t, before)
	require.NoError(t, second.err)
	require.Equal(t, "first-rename", second.value)
}

// TestAPIKeyDeleteLockSerializesDeletes checks the lock an API key delete
// takes: a second delete of the same key waits for the first and then finds
// the key gone, so only one of them records the deletion.
func TestAPIKeyDeleteLockSerializesDeletes(t *testing.T) {
	f := newNetworkRowLockFixture(t)
	ctx := t.Context()
	_, err := f.first.GetNetworkPasswordForUpdate(ctx, f.keyID)
	require.NoError(t, err)
	require.NoError(t, f.first.DeleteNetworkPassword(ctx, f.keyID))

	locked := startNetworkRowLockSecond(t, f, func(q dbscope.NetworkQueries, _ pgx.Tx) (struct{}, error) {
		_, err := q.GetNetworkPasswordForUpdate(ctx, f.keyID)
		return struct{}{}, err
	})
	waitForLockWaiter(t, f.pool)

	require.NoError(t, f.firstTx.Commit(ctx))
	require.ErrorIs(t, awaitNetworkRowLockSecond(t, locked).err, pgx.ErrNoRows)
}

// TestServerhostPasswordsLockBlocksAPIKeyDeletes checks the lock a serverhost
// delete takes on the host's passwords before it records them: a password
// delete of one of them waits until the serverhost delete ends, so the
// deletion is not recorded twice.
func TestServerhostPasswordsLockBlocksAPIKeyDeletes(t *testing.T) {
	f := newNetworkRowLockFixture(t)
	ctx := t.Context()
	serverhost, err := f.queries.RegisterServerhost(ctx, db.RegisterServerhostParams{HostName: "lock-host", MaximumMemory: 4096})
	require.NoError(t, err)
	_, err = f.pool.Exec(ctx, `UPDATE mc_network_passwords SET name = $1 WHERE id = $2`,
		"serverhost-"+serverhost.ID.String(), f.keyID)
	require.NoError(t, err)
	passwords, err := f.first.GetServerhostPasswordsForUpdate(ctx, serverhost.ID)
	require.NoError(t, err)
	require.Len(t, passwords, 1)

	locked := startNetworkRowLockSecond(t, f, func(q dbscope.NetworkQueries, _ pgx.Tx) (struct{}, error) {
		_, err := q.GetNetworkPasswordForUpdate(ctx, f.keyID)
		return struct{}{}, err
	})
	waitForLockWaiter(t, f.pool)

	require.NoError(t, f.firstTx.Commit(ctx))
	require.NoError(t, awaitNetworkRowLockSecond(t, locked).err)
}
