// Package election coordinates database-backed controller leader election.
package election

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"controller-v2/internal/db"
	"controller-v2/internal/wideevent"
)

type leaderElectionQueries interface {
	CreateOrUpdateController(ctx context.Context, id string) (db.Controller, error)
	TryBecomeLeader(ctx context.Context, leaderID string) (db.LeaderElection, error)
}

// LeaderElection tracks and renews this controller's leadership lease.
type LeaderElection struct {
	queries             leaderElectionQueries
	currentControllerID string
	isLeader            bool
	mu                  sync.RWMutex
}

// NewLeaderElection creates a leader election participant for the controller.
func NewLeaderElection(queries leaderElectionQueries, currentControllerID string) *LeaderElection {
	return &LeaderElection{
		queries:             queries,
		currentControllerID: currentControllerID,
		isLeader:            false,
	}
}

// IsLeader reports whether the latest election attempt granted this controller leadership.
func (l *LeaderElection) IsLeader() bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.isLeader
}

func (l *LeaderElection) setLeaderStatus(isLeader bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	changed := l.isLeader != isLeader
	l.isLeader = isLeader
	return changed
}

func (l *LeaderElection) tryElection(ctx context.Context) error {
	electionEvent := l.newElectionEvent()
	defer wideevent.Emit(electionEvent)

	if err := l.updateControllerHeartbeat(ctx); err != nil {
		leaderStatusChanged := l.setLeaderStatus(false)
		electionEvent.Add(
			zap.Bool("is_leader", false),
			zap.Bool("leader_status_changed", leaderStatusChanged),
		)
		electionEvent.SetError("heartbeat_update_failed", err.Error())
		return fmt.Errorf("failed to update controller heartbeat: %w", err)
	}
	electionEvent.Add(zap.Bool("heartbeat_updated", true))

	electionState, err := l.tryBecomeLeader(ctx)
	if err != nil {
		leaderStatusChanged := l.setLeaderStatus(false)
		electionEvent.Add(
			zap.Bool("is_leader", false),
			zap.Bool("leader_status_changed", leaderStatusChanged),
		)
		if errors.Is(err, pgx.ErrNoRows) {
			electionEvent.Add(zap.String("election_result", "held_by_other_controller"))
			electionEvent.SetSuccess()
			return nil
		}
		electionEvent.SetError("try_become_leader_failed", err.Error())
		return fmt.Errorf("failed to attempt leader election: %w", err)
	}

	l.recordElectionResult(electionEvent, electionState)
	electionEvent.SetSuccess()
	return nil
}

func (l *LeaderElection) newElectionEvent() *wideevent.WideEvent {
	electionEvent := wideevent.New("leader_election")
	electionEvent.Operation = "try_election"
	electionEvent.Add(
		zap.Bool("was_leader", l.IsLeader()),
		zap.String("candidate_controller_id", l.currentControllerID),
	)
	return electionEvent
}

func (l *LeaderElection) updateControllerHeartbeat(ctx context.Context) error {
	_, err := l.queries.CreateOrUpdateController(ctx, l.currentControllerID)
	return err
}

func (l *LeaderElection) tryBecomeLeader(ctx context.Context) (db.LeaderElection, error) {
	return l.queries.TryBecomeLeader(ctx, l.currentControllerID)
}

func (l *LeaderElection) recordElectionResult(electionEvent *wideevent.WideEvent, electionState db.LeaderElection) {
	isLeader := electionState.LeaderID == l.currentControllerID
	leaderStatusChanged := l.setLeaderStatus(isLeader)
	electionEvent.Add(
		zap.String("leader_id", electionState.LeaderID),
		zap.Bool("is_leader", isLeader),
		zap.Bool("leader_status_changed", leaderStatusChanged),
		zap.Time("lease_expires_at", electionState.LeaseExpires.Time),
	)
	if isLeader {
		electionEvent.Add(zap.String("election_result", "leader"))
		return
	}
	electionEvent.Add(zap.String("election_result", "follower"))
}

// TryElection refreshes the controller heartbeat and reports whether this
// controller holds leadership after the attempt.
func (l *LeaderElection) TryElection(ctx context.Context) (bool, error) {
	err := l.tryElection(ctx)
	return l.IsLeader(), err
}

// TryRunAsLeader invokes fn when this controller is the current leader.
func (l *LeaderElection) TryRunAsLeader(fn func()) bool {
	if !l.IsLeader() {
		return false
	}

	fn()
	return true
}
