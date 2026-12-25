package web

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var errAuditInsertOutsideTx = errors.New("audit event recorded outside the write's transaction")

// auditInsertQueryName matches the sqlc queries that insert audit events.
var auditInsertQueryName = regexp.MustCompile(`-- name: InsertAuditEvents? `)

// auditInsertTxGuardFake is a handler test fake that is its own transaction.
type auditInsertTxGuardFake interface {
	db.DBTX
	networkTransactionBeginner
}

// auditInsertTxGuard is the plain connection in front of a fake that is its
// own transaction. It passes every statement to the fake but fails audit
// inserts, so a write that records its audit event on s.queries instead of
// its transaction's queries fails. Begin returns the fake's transaction,
// which accepts audit inserts. Use it as a scoped request's executor and
// txBeginner.
type auditInsertTxGuard struct {
	t    *testing.T
	fake auditInsertTxGuardFake
}

func newAuditInsertTxGuard(t *testing.T, fake auditInsertTxGuardFake) auditInsertTxGuard {
	return auditInsertTxGuard{t: t, fake: fake}
}

func (g auditInsertTxGuard) reject(query string) error {
	if !auditInsertQueryName.MatchString(query) {
		return nil
	}
	g.t.Helper()
	g.t.Error(errAuditInsertOutsideTx)
	return errAuditInsertOutsideTx
}

func (g auditInsertTxGuard) Begin(ctx context.Context) (pgx.Tx, error) {
	return g.fake.Begin(ctx)
}

func (g auditInsertTxGuard) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	if err := g.reject(query); err != nil {
		return pgconn.CommandTag{}, err
	}
	return g.fake.Exec(ctx, query, args...)
}

func (g auditInsertTxGuard) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	if err := g.reject(query); err != nil {
		return nil, err
	}
	return g.fake.Query(ctx, query, args...)
}

func (g auditInsertTxGuard) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if err := g.reject(query); err != nil {
		return auditInsertTxGuardRow{err: err}
	}
	return g.fake.QueryRow(ctx, query, args...)
}

type auditInsertTxGuardRow struct{ err error }

func (r auditInsertTxGuardRow) Scan(...any) error { return r.err }
