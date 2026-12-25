package web

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"controller-v2/internal/dbscope"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func deadlockError() error {
	return &pgconn.PgError{Code: deadlockDetectedCode, Message: "deadlock detected"}
}

func TestTransactionRetryPolicyRetriesOnlyDeadlocksAndBoundsAttempts(t *testing.T) {
	policy := transactionRetryPolicy{attempts: 3, baseDelay: 40 * time.Millisecond}
	for _, test := range []struct {
		name      string
		attempt   int
		err       error
		jitter    float64
		wantRetry bool
		wantDelay time.Duration
	}{
		{name: "first deadlock", attempt: 1, err: deadlockError(), wantRetry: true, wantDelay: 40 * time.Millisecond},
		{name: "second deadlock doubles", attempt: 2, err: deadlockError(), wantRetry: true, wantDelay: 80 * time.Millisecond},
		{name: "jitter shortens by up to half", attempt: 1, err: deadlockError(), jitter: 0.5, wantRetry: true, wantDelay: 30 * time.Millisecond},
		{name: "wrapped deadlock", attempt: 1, err: fmt.Errorf("delete network: %w", deadlockError()), wantRetry: true, wantDelay: 40 * time.Millisecond},
		{name: "last attempt", attempt: 3, err: deadlockError()},
		{name: "success", attempt: 1},
		{name: "another database error", attempt: 1, err: &pgconn.PgError{Code: "40001"}},
		{name: "not a database error", attempt: 1, err: errors.New("deadlock detected")},
		{name: "opaque audit failure", attempt: 1, err: auditRecordFailure("record audit event", deadlockError())},
	} {
		t.Run(test.name, func(t *testing.T) {
			delay, retry := policy.retryDelay(test.attempt, test.err, test.jitter)

			require.Equal(t, test.wantRetry, retry)
			require.Equal(t, test.wantDelay, delay)
		})
	}
}

func TestRetryTransactionRerunsDeadlockVictims(t *testing.T) {
	policy := transactionRetryPolicy{attempts: 3, baseDelay: time.Millisecond}

	runs := 0
	attempts, err := retryTransaction(t.Context(), policy, func() error {
		runs++
		if runs == 1 {
			return deadlockError()
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 2, attempts)
	require.Equal(t, 2, runs)

	runs = 0
	attempts, err = retryTransaction(t.Context(), policy, func() error {
		runs++
		return deadlockError()
	})
	require.True(t, isDeadlock(err))
	require.Equal(t, 3, attempts, "attempts are bounded")
	require.Equal(t, 3, runs)
}

func TestRetryTransactionStopsWaitingWhenTheRequestEnds(t *testing.T) {
	policy := transactionRetryPolicy{attempts: 3, baseDelay: time.Hour}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	runs := 0
	attempts, err := retryTransaction(ctx, policy, func() error {
		runs++
		return deadlockError()
	})

	require.Equal(t, 1, attempts)
	require.Equal(t, 1, runs)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, isDeadlock(err))
}

func sweepForeignKeyViolation(constraint string) error {
	return fmt.Errorf("%w: %w", dbscope.ErrNetworkRowsSweep,
		&pgconn.PgError{Code: foreignKeyViolationCode, ConstraintName: constraint})
}

func TestNetworkDeleteRetriesDeadlocksAndSweepRaces(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "deadlock", err: deadlockError(), want: true},
		{name: "sweep missed a server of a group", err: sweepForeignKeyViolation("servers_server_group_id_fkey"), want: true},
		{name: "sweep missed a server of a persistent server", err: sweepForeignKeyViolation("servers_persistent_server_id_fkey"), want: true},
		{name: "sweep missed a server on a serverhost", err: sweepForeignKeyViolation("servers_serverhost_id_fkey"), want: true},
		{name: "sweep missed a persistent server of a blueprint", err: sweepForeignKeyViolation("persistent_servers_blueprint_id_fkey"), want: true},
		{name: "sweep missed a persistent server on a serverhost", err: sweepForeignKeyViolation("persistent_servers_serverhost_id_fkey"), want: true},
		{name: "sweep missed a group of a blueprint", err: sweepForeignKeyViolation("server_groups_blueprint_id_fkey"), want: true},
		{name: "sweep fails another foreign key", err: sweepForeignKeyViolation("servers_mc_network_id_fkey")},
		{name: "server foreign key outside the sweep", err: &pgconn.PgError{Code: foreignKeyViolationCode, ConstraintName: "servers_server_group_id_fkey"}},
		{name: "sweep fails otherwise", err: fmt.Errorf("%w: %w", dbscope.ErrNetworkRowsSweep, &pgconn.PgError{Code: "23505", ConstraintName: "servers_server_group_id_fkey"})},
		{name: "opaque audit failure", err: auditRecordFailure("record audit event", sweepForeignKeyViolation("servers_server_group_id_fkey"))},
		{name: "success"},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, isRetryableNetworkDeleteError(test.err))
		})
	}
}

func TestNetworkDeleteRetryPolicyUsesItsClassification(t *testing.T) {
	policy := networkDeleteRetryPolicy

	_, retry := policy.retryDelay(1, sweepForeignKeyViolation("servers_server_group_id_fkey"), 0)
	require.True(t, retry)
	_, retry = policy.retryDelay(policy.attempts, sweepForeignKeyViolation("servers_server_group_id_fkey"), 0)
	require.False(t, retry, "exhausted retries surface the error")
	_, retry = policy.retryDelay(1, sweepForeignKeyViolation("servers_mc_network_id_fkey"), 0)
	require.False(t, retry)
}
