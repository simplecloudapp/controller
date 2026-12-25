package reconciliation

import (
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func dbCleanupCutoff(timestamp time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{
		Time:  timestamp,
		Valid: true,
	}
}
