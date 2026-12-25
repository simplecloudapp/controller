package web

import (
	"context"
	"fmt"

	"controller-v2/internal/dbscope"

	"github.com/jackc/pgx/v5"
)

type networkTransactionBeginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

// networkTransactionBeginner resolves the transaction capability before creating
// a scoped request, without exposing the unscoped pool to its handlers.
func (s *HTTPServer) networkTransactionBeginner() networkTransactionBeginner {
	if s.txBeginner != nil {
		return s.txBeginner
	}
	if s.dbPool != nil {
		return s.dbPool
	}
	return nil
}

func (s *HTTPNetworkScopedRequest) withNetworkTransaction(
	ctx context.Context,
	fn func(dbscope.NetworkQueries) error,
) error {
	beginner := s.txBeginner
	if beginner == nil {
		return fmt.Errorf("network transaction beginner is not configured")
	}

	tx, err := beginner.Begin(ctx)
	if err != nil {
		return err
	}

	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()

	txQueries := s.queries.WithExecutor(tx)
	if err := fn(txQueries); err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return err
	}
	committed = true
	return nil
}
