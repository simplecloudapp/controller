package networkstate

import (
	"context"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
)

// primaryDatabase runs statements and transactions on the primary.
type primaryDatabase interface {
	db.DBTX
	BeginTx(ctx context.Context, options pgx.TxOptions) (pgx.Tx, error)
}

// consistentRead reads rows and the revision that labels them in one
// snapshot. The history id read fails on a standby, so such a transaction
// fails there instead of labelling its rows with a run that is not the
// primary's.
var consistentRead = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
