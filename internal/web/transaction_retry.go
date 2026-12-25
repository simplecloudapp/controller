package web

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"controller-v2/internal/dbscope"

	"github.com/jackc/pgx/v5/pgconn"
)

// deadlockDetectedCode is the SQLSTATE Postgres aborts a deadlock victim
// with. The victim's transaction is aborted, so only rerunning the whole
// transaction can succeed.
const deadlockDetectedCode = "40P01"

// foreignKeyViolationCode is the SQLSTATE of a foreign key violation.
const foreignKeyViolationCode = "23503"

func isDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == deadlockDetectedCode
}

// sweptRowForeignKeys are the foreign keys of rows a writer can insert that
// reference rows a network delete sweeps: servers referencing groups,
// persistent servers, and serverhosts, and persistent servers and groups, as
// a conversion creates them, referencing blueprints and serverhosts. A row
// inserted while the sweep waits, and committed after the sweep's snapshot,
// fails one of them once the sweep deletes the row it references. Foreign
// keys that cascade cannot fail.
var sweptRowForeignKeys = map[string]bool{
	"servers_server_group_id_fkey":          true,
	"servers_persistent_server_id_fkey":     true,
	"servers_serverhost_id_fkey":            true,
	"persistent_servers_blueprint_id_fkey":  true,
	"persistent_servers_serverhost_id_fkey": true,
	"server_groups_blueprint_id_fkey":       true,
}

// isRetryableNetworkDeleteError reports whether a network delete transaction
// that failed with err can succeed when rerun: Postgres aborted it as a
// deadlock victim, or its sweep missed a row committed concurrently, which a
// rerun sees and deletes. Other errors, including audit recording failures,
// are final.
func isRetryableNetworkDeleteError(err error) bool {
	if isDeadlock(err) {
		return true
	}
	if !errors.Is(err, dbscope.ErrNetworkRowsSweep) {
		return false
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == foreignKeyViolationCode && sweptRowForeignKeys[pgErr.ConstraintName]
}

// transactionRetryPolicy bounds how often a transaction that failed with a
// retryable error is rerun.
type transactionRetryPolicy struct {
	// retryable reports whether a rerun can succeed after an error. Nil
	// retries deadlock victims only.
	retryable func(error) bool
	// attempts is the most times the transaction runs, the first included.
	attempts int
	// baseDelay is the backoff before the second attempt. It doubles for
	// each later one and is jittered down by up to half.
	baseDelay time.Duration
}

// networkDeleteRetryPolicy reruns network deletes, which can deadlock with
// writers that hold a key share lock on the network and wait for one of its
// rows, and can miss rows such writers commit; see
// dbscope.NetworkQueries.DeleteNetworkCascade.
var networkDeleteRetryPolicy = transactionRetryPolicy{
	retryable: isRetryableNetworkDeleteError,
	attempts:  3,
	baseDelay: 50 * time.Millisecond,
}

// retryDelay decides whether to rerun after attempt, counted from 1, failed
// with err, and how long to wait first. jitter in [0, 1) shortens the wait by
// up to half.
func (p transactionRetryPolicy) retryDelay(attempt int, err error, jitter float64) (time.Duration, bool) {
	retryable := p.retryable
	if retryable == nil {
		retryable = isDeadlock
	}
	if attempt >= p.attempts || !retryable(err) {
		return 0, false
	}
	backoff := p.baseDelay << (attempt - 1)
	return backoff - time.Duration(jitter*float64(backoff/2)), true
}

// retryTransaction runs run, which must run one whole transaction, until it
// does not fail retryably or policy allows no more attempts. It
// returns how often run ran and its last error. A done ctx stops it waiting
// and returns that error instead.
func retryTransaction(ctx context.Context, policy transactionRetryPolicy, run func() error) (int, error) {
	for attempt := 1; ; attempt++ {
		err := run()
		delay, retry := policy.retryDelay(attempt, err, rand.Float64())
		if !retry {
			return attempt, err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return attempt, errors.Join(err, ctx.Err())
		case <-timer.C:
		}
	}
}
