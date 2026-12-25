package web

import (
	"context"
	"errors"
	"fmt"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/dbscope"

	"github.com/jackc/pgx/v5"
)

type networkRegistrationQueries interface {
	RegisterMCNetwork(ctx context.Context, arg db.RegisterMCNetworkParams) (db.McNetwork, error)
	AddNetworkPassword(ctx context.Context, arg db.AddNetworkPasswordParams) (db.McNetworkPassword, error)
	// InTransaction returns queries running in the registration's
	// transaction, for recording audit events.
	InTransaction(queries dbscope.NetworkQueries) dbscope.NetworkQueries
}

type networkRegistrationUnitOfWork interface {
	Run(ctx context.Context, work func(networkRegistrationQueries) error) error
}

const networkRegistrationRollbackTimeout = 5 * time.Second

type transactionalNetworkRegistrationUnitOfWork struct {
	beginner networkTransactionBeginner
}

func (u transactionalNetworkRegistrationUnitOfWork) Run(
	ctx context.Context,
	work func(networkRegistrationQueries) error,
) (runErr error) {
	tx, err := u.beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin network registration transaction: %w", err)
	}

	committed := false
	defer func() {
		if committed {
			return
		}

		rollbackCtx, cancel := context.WithTimeout(
			context.WithoutCancel(ctx),
			networkRegistrationRollbackTimeout,
		)
		defer cancel()
		if rollbackErr := tx.Rollback(rollbackCtx); rollbackErr != nil &&
			!errors.Is(rollbackErr, pgx.ErrTxClosed) {
			runErr = errors.Join(
				runErr,
				fmt.Errorf("roll back network registration transaction: %w", rollbackErr),
			)
		}
	}()

	if err := work(transactionalNetworkRegistrationQueries{tx: tx}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit network registration transaction: %w", err)
	}
	committed = true
	return nil
}

// transactionalNetworkRegistrationQueries runs a registration's queries in its
// transaction.
type transactionalNetworkRegistrationQueries struct {
	tx pgx.Tx
}

func (q transactionalNetworkRegistrationQueries) RegisterMCNetwork(
	ctx context.Context,
	arg db.RegisterMCNetworkParams,
) (db.McNetwork, error) {
	return db.New(q.tx).RegisterMCNetwork(ctx, arg)
}

func (q transactionalNetworkRegistrationQueries) AddNetworkPassword(
	ctx context.Context,
	arg db.AddNetworkPasswordParams,
) (db.McNetworkPassword, error) {
	return db.New(q.tx).AddNetworkPassword(ctx, arg)
}

func (q transactionalNetworkRegistrationQueries) InTransaction(queries dbscope.NetworkQueries) dbscope.NetworkQueries {
	return queries.WithExecutor(q.tx)
}
