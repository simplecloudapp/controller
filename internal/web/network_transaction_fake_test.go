package web

import (
	"context"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// passthroughTx runs a transaction's statements on a test's DBTX and counts
// how the transaction ended. Unimplemented pgx.Tx methods panic.
type passthroughTx struct {
	pgx.Tx
	dbtx      db.DBTX
	commits   int
	rollbacks int
}

func (tx *passthroughTx) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	return tx.dbtx.Exec(ctx, query, args...)
}

func (tx *passthroughTx) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	return tx.dbtx.Query(ctx, query, args...)
}

func (tx *passthroughTx) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	return tx.dbtx.QueryRow(ctx, query, args...)
}

func (tx *passthroughTx) Commit(context.Context) error {
	tx.commits++
	return nil
}

func (tx *passthroughTx) Rollback(context.Context) error {
	tx.rollbacks++
	return nil
}

// passthroughTxBeginner begins passthroughTx transactions on one DBTX.
type passthroughTxBeginner struct {
	tx     *passthroughTx
	begins int
}

func newPassthroughTxBeginner(dbtx db.DBTX) *passthroughTxBeginner {
	return &passthroughTxBeginner{tx: &passthroughTx{dbtx: dbtx}}
}

func (b *passthroughTxBeginner) Begin(context.Context) (pgx.Tx, error) {
	b.begins++
	return b.tx, nil
}
