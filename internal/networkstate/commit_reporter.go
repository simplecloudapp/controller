package networkstate

import (
	"context"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

// CommitReporter is called after a write to a network committed. It wakes
// the relays for the write and returns the network's head, which is then at
// or above the write's revision. It is an interface so that tests can
// replace the database read.
type CommitReporter interface {
	ReportCommit(ctx context.Context, networkID pgtype.UUID) (Head, error)
}

// PrimaryCommitReporter reads the head on the primary, the only database
// whose head already holds every committed write, and announces the write to
// the relays of every controller.
type PrimaryCommitReporter struct {
	database  db.DBTX
	publisher subjectPublisher
}

// NewPrimaryCommitReporter creates a commit reporter. database must connect
// to the primary.
func NewPrimaryCommitReporter(database db.DBTX, publisher subjectPublisher) PrimaryCommitReporter {
	return PrimaryCommitReporter{database: database, publisher: publisher}
}

// ReportCommit announces the write also when the head read fails, because the
// write did commit.
func (r PrimaryCommitReporter) ReportCommit(ctx context.Context, networkID pgtype.UUID) (Head, error) {
	head, err := readHead(ctx, r.database, networkID)
	// A lost announcement does no harm: the relay also runs a round every
	// second.
	_ = r.publisher.Publish(changeAnnouncementSubject, networkID.Bytes[:])
	return head, err
}
