package controller

import (
	"context"
	"fmt"

	"controller-v2/internal/db"
	"controller-v2/internal/logger"

	"github.com/jackc/pgx/v5"
)

type transactionBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// ClusterLeaver takes a stopping controller out of the cluster and tells the
// other controllers, so the leader assigns its networks to others at once and
// not after its heartbeat has run out, and the other controllers do not wait
// for its leader lease to run out.
type ClusterLeaver struct {
	database            transactionBeginner
	publisher           announcementPublisher
	currentControllerID string
}

// NewClusterLeaver creates a cluster leaver for the controller with
// currentControllerID.
func NewClusterLeaver(
	database transactionBeginner,
	publisher announcementPublisher,
	currentControllerID string,
) *ClusterLeaver {
	return &ClusterLeaver{
		database:            database,
		publisher:           publisher,
		currentControllerID: currentControllerID,
	}
}

// LeaveCluster unassigns this controller's networks, deletes its controller
// row and ends its leader lease, in one transaction, and then announces the
// leave to the other controllers. Call it only after the controller's work has
// stopped: the controller row is gone afterwards, so a later heartbeat would
// register the controller again.
func (l *ClusterLeaver) LeaveCluster(ctx context.Context) error {
	tx, err := l.database.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin leaving the cluster: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	queries := db.New(tx)
	// Assigning a network to this controller takes a key share lock on its
	// controller row. Locking the row first waits for an assignment that has
	// not committed yet, so the unassign below includes it; without the lock,
	// the delete would fail on that assignment. An assignment that starts
	// while the lock is held fails on the foreign key once the row is gone,
	// and the leader assigns the network at its next step.
	if err := queries.LockController(ctx, l.currentControllerID); err != nil {
		return fmt.Errorf("lock controller: %w", err)
	}
	if err := queries.UnassignControllerFromNetworks(ctx, l.currentControllerID); err != nil {
		return fmt.Errorf("unassign networks: %w", err)
	}
	if err := queries.DeleteController(ctx, l.currentControllerID); err != nil {
		return fmt.Errorf("delete controller: %w", err)
	}
	if err := queries.ExpireLeaseOfLeader(ctx, l.currentControllerID); err != nil {
		return fmt.Errorf("expire leader lease: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit leaving the cluster: %w", err)
	}
	l.announceClusterLeave()
	return nil
}

func (l *ClusterLeaver) announceClusterLeave() {
	if err := l.publisher.Publish(clusterLeaveAnnouncementSubject, []byte(l.currentControllerID)); err != nil {
		logger.ErrorWithError(
			"Failed to announce the cluster leave; the leave is committed, and the leader assigns the freed networks at its next timed step",
			err,
		)
	}
}
