//go:build integration

package dbscope

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type transactionBeginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

func TestPluginTargetAdvisoryLockSerializesSameTargetUntilTransactionEnds(t *testing.T) {
	const lockWait = 200 * time.Millisecond
	database, ok := integrationEnvironment.DB().(transactionBeginner)
	require.True(t, ok, "integration database must support explicit transactions")

	holder := beginLockTransaction(t, database)
	contender := beginLockTransaction(t, database)
	require.NotEqual(t, holder.Conn().PgConn().PID(), contender.Conn().PgConn().PID(),
		"holder and contender must use distinct PostgreSQL connections")

	networkID := fixtureUUID(t, 3001)
	targetID := fixtureUUID(t, 3002)
	differentTargetID := fixtureUUID(t, 3003)
	holderScope := NewNetworkQueries(holder, networkID)
	contenderScope := NewNetworkQueries(contender, networkID)

	require.NoError(t, holderScope.AcquirePluginTargetLock(t.Context(), "server_group", targetID),
		"holder acquires the target lock")
	require.NoError(t, contenderScope.AcquirePluginTargetLock(t.Context(), "server_group", differentTargetID),
		"a different target remains independently lockable")

	blockedCtx, cancel := context.WithTimeout(t.Context(), lockWait)
	started := time.Now()
	err := contenderScope.AcquirePluginTargetLock(blockedCtx, "server_group", targetID)
	elapsed := time.Since(started)
	cancel()
	require.ErrorIs(t, err, context.DeadlineExceeded, "same target must block until the bounded context cancels")
	assert.GreaterOrEqual(t, elapsed, lockWait/2, "same-target acquisition must actually wait on the held lock")
	assert.Less(t, elapsed, 2*time.Second, "same-target cancellation must remain bounded")

	rollbackTransaction(t, contender)
	rollbackTransaction(t, holder)

	successor := beginLockTransaction(t, database)
	successorScope := NewNetworkQueries(successor, networkID)
	require.NoError(t, successorScope.AcquirePluginTargetLock(t.Context(), "server_group", targetID),
		"same target becomes lockable after the holder transaction ends")
	rollbackTransaction(t, successor)
}

func beginLockTransaction(t *testing.T, database transactionBeginner) pgx.Tx {
	t.Helper()
	transaction, err := database.Begin(t.Context())
	require.NoError(t, err, "begin advisory-lock transaction")
	t.Cleanup(func() {
		if cleanupErr := rollbackLockTransaction(transaction); cleanupErr != nil {
			t.Errorf("clean up advisory-lock transaction: %v", cleanupErr)
		}
	})
	return transaction
}

func rollbackTransaction(t *testing.T, transaction pgx.Tx) {
	t.Helper()
	require.NoError(t, rollbackLockTransaction(transaction), "roll back advisory-lock transaction")
}

func rollbackLockTransaction(transaction pgx.Tx) error {
	if transaction == nil {
		return nil
	}
	connectionClosed := transaction.Conn() == nil || transaction.Conn().IsClosed()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := transaction.Rollback(ctx)
	if connectionClosed || errors.Is(err, pgx.ErrTxClosed) {
		return nil
	}
	return err
}
