package networkstate

import (
	"context"
	"fmt"
	"strconv"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

// Head is a network's history id and revision, read in one statement.
// Clients compare history ids for equality only.
type Head struct {
	HistoryID uint64
	Revision  uint64
}

// The revision is meaningful only within its history. Send both headers
// together so clients can decide whether their copy covers a write or event.
const (
	HistoryIDHeader = "X-SC-State-History"
	RevisionHeader  = "X-SC-State-Revision"
)

func readHead(ctx context.Context, database db.DBTX, networkID pgtype.UUID) (Head, error) {
	row, err := db.New(database).GetNetworkStateHead(ctx, networkID)
	if err != nil {
		return Head{}, fmt.Errorf("read network state head: %w", err)
	}
	return Head{HistoryID: uint64(row.HistoryID), Revision: uint64(row.Revision)}, nil
}

// headerSetter is an http.Header or a nats.Header.
type headerSetter interface {
	Set(key, value string)
}

// SetHeaders sets the history id and revision headers to h.
func (h Head) SetHeaders(header headerSetter) {
	header.Set(HistoryIDHeader, strconv.FormatUint(h.HistoryID, 10))
	header.Set(RevisionHeader, strconv.FormatUint(h.Revision, 10))
}
