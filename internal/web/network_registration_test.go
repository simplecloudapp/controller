package web

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type networkRegistrationBeginner struct {
	tx    pgx.Tx
	err   error
	calls int
}

func (b *networkRegistrationBeginner) Begin(_ context.Context) (pgx.Tx, error) {
	b.calls++
	return b.tx, b.err
}

type networkRegistrationContextKey struct{}

type networkRegistrationTx struct {
	pgx.Tx
	commitErr           error
	rollbackErr         error
	commitCalls         int
	rollbackCalls       int
	rollbackContextErr  error
	rollbackDeadline    time.Time
	rollbackHasDeadline bool
	rollbackValue       any
}

func (tx *networkRegistrationTx) Commit(_ context.Context) error {
	tx.commitCalls++
	return tx.commitErr
}

func (tx *networkRegistrationTx) Rollback(ctx context.Context) error {
	tx.rollbackCalls++
	tx.rollbackContextErr = ctx.Err()
	tx.rollbackDeadline, tx.rollbackHasDeadline = ctx.Deadline()
	tx.rollbackValue = ctx.Value(networkRegistrationContextKey{})
	return tx.rollbackErr
}

func TestTransactionalNetworkRegistrationUnitOfWorkCommitsSuccessfulWork(t *testing.T) {
	tx := &networkRegistrationTx{}
	beginner := &networkRegistrationBeginner{tx: tx}
	unitOfWork := transactionalNetworkRegistrationUnitOfWork{beginner: beginner}
	workCalls := 0

	err := unitOfWork.Run(t.Context(), func(queries networkRegistrationQueries) error {
		workCalls++
		if queries == nil {
			t.Fatal("transaction queries are nil")
		}
		return nil
	})

	if err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if beginner.calls != 1 {
		t.Fatalf("Begin() calls = %d, want 1", beginner.calls)
	}
	if workCalls != 1 {
		t.Fatalf("work calls = %d, want 1", workCalls)
	}
	if tx.commitCalls != 1 {
		t.Fatalf("Commit() calls = %d, want 1", tx.commitCalls)
	}
	if tx.rollbackCalls != 0 {
		t.Fatalf("Rollback() calls = %d, want 0", tx.rollbackCalls)
	}
}

func TestTransactionalNetworkRegistrationUnitOfWorkReturnsBeginFailureWithoutWork(t *testing.T) {
	beginErr := errors.New("database unavailable")
	beginner := &networkRegistrationBeginner{err: beginErr}
	unitOfWork := transactionalNetworkRegistrationUnitOfWork{beginner: beginner}
	workCalls := 0

	err := unitOfWork.Run(t.Context(), func(networkRegistrationQueries) error {
		workCalls++
		return nil
	})

	if !errors.Is(err, beginErr) {
		t.Fatalf("Run() error = %v, want wrapped %v", err, beginErr)
	}
	if workCalls != 0 {
		t.Fatalf("work calls = %d, want 0", workCalls)
	}
}

func TestTransactionalNetworkRegistrationUnitOfWorkRollsBackWithDetachedBoundedContext(t *testing.T) {
	workErr := errors.New("password insert failed")
	rollbackErr := errors.New("rollback failed")
	tx := &networkRegistrationTx{rollbackErr: rollbackErr}
	beginner := &networkRegistrationBeginner{tx: tx}
	unitOfWork := transactionalNetworkRegistrationUnitOfWork{beginner: beginner}
	ctx := context.WithValue(t.Context(), networkRegistrationContextKey{}, "request-value")
	ctx, cancel := context.WithCancel(ctx)
	cancel()

	err := unitOfWork.Run(ctx, func(networkRegistrationQueries) error {
		return workErr
	})

	if !errors.Is(err, workErr) {
		t.Fatalf("Run() error = %v, want primary work error %v", err, workErr)
	}
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("Run() error = %v, want joined rollback error %v", err, rollbackErr)
	}
	if tx.commitCalls != 0 {
		t.Fatalf("Commit() calls = %d, want 0", tx.commitCalls)
	}
	if tx.rollbackCalls != 1 {
		t.Fatalf("Rollback() calls = %d, want 1", tx.rollbackCalls)
	}
	if err := tx.rollbackContextErr; err != nil {
		t.Fatalf("rollback context error = %v, want active detached context", err)
	}
	if got := tx.rollbackValue; got != "request-value" {
		t.Fatalf("rollback context value = %v, want request-value", got)
	}
	if !tx.rollbackHasDeadline {
		t.Fatal("rollback context has no deadline")
	}
	if remaining := time.Until(tx.rollbackDeadline); remaining <= 0 || remaining > networkRegistrationRollbackTimeout {
		t.Fatalf("rollback context remaining time = %v, want within (0, %v]", remaining, networkRegistrationRollbackTimeout)
	}
}

func TestTransactionalNetworkRegistrationUnitOfWorkRollsBackCommitFailure(t *testing.T) {
	commitErr := errors.New("commit failed")
	tx := &networkRegistrationTx{
		commitErr:   commitErr,
		rollbackErr: pgx.ErrTxClosed,
	}
	unitOfWork := transactionalNetworkRegistrationUnitOfWork{
		beginner: &networkRegistrationBeginner{tx: tx},
	}

	err := unitOfWork.Run(t.Context(), func(networkRegistrationQueries) error {
		return nil
	})

	if !errors.Is(err, commitErr) {
		t.Fatalf("Run() error = %v, want wrapped %v", err, commitErr)
	}
	if tx.commitCalls != 1 {
		t.Fatalf("Commit() calls = %d, want 1", tx.commitCalls)
	}
	if tx.rollbackCalls != 1 {
		t.Fatalf("Rollback() calls = %d, want 1", tx.rollbackCalls)
	}
	if errors.Is(err, pgx.ErrTxClosed) {
		t.Fatalf("Run() error = %v, should ignore pgx.ErrTxClosed from rollback", err)
	}
}
