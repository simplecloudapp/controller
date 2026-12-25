package election

import (
	"context"
	"errors"
	"testing"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
)

func TestTryElectionReportsCurrentLeadership(t *testing.T) {
	tests := []struct {
		name       string
		leaderID   string
		tryErr     error
		wantLeader bool
		wantError  bool
	}{
		{name: "current controller is leader", leaderID: "controller-1", wantLeader: true},
		{name: "another controller is leader", leaderID: "controller-2"},
		{name: "no row means lease held elsewhere", tryErr: pgx.ErrNoRows},
		{name: "database error", tryErr: errors.New("database unavailable"), wantError: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			election := NewLeaderElection(&fakeElectionQueries{
				tryBecomeLeader: func(context.Context, string) (db.LeaderElection, error) {
					return db.LeaderElection{LeaderID: test.leaderID}, test.tryErr
				},
			}, "controller-1")

			isLeader, err := election.TryElection(t.Context())

			if (err != nil) != test.wantError {
				t.Fatalf("TryElection() error = %v; wantError %t", err, test.wantError)
			}
			if isLeader != test.wantLeader {
				t.Fatalf("TryElection() leader = %t; want %t", isLeader, test.wantLeader)
			}
			if election.IsLeader() != test.wantLeader {
				t.Fatalf("stored leader state = %t; want %t", election.IsLeader(), test.wantLeader)
			}
		})
	}
}

func TestTryElectionReportsHeartbeatFailureAndStepsDown(t *testing.T) {
	heartbeatErr := errors.New("heartbeat unavailable")
	queries := &fakeElectionQueries{}
	election := NewLeaderElection(queries, "controller-1")
	isLeader, err := election.TryElection(t.Context())
	if err != nil || !isLeader {
		t.Fatalf("initial TryElection() = (%t, %v); want leader success", isLeader, err)
	}
	queries.heartbeatErr = heartbeatErr

	isLeader, err = election.TryElection(t.Context())

	if !errors.Is(err, heartbeatErr) {
		t.Fatalf("TryElection() error = %v; want wrapped %v", err, heartbeatErr)
	}
	if isLeader || election.IsLeader() {
		t.Fatal("heartbeat failure did not clear leadership")
	}
}

type fakeElectionQueries struct {
	heartbeatErr    error
	tryBecomeLeader func(context.Context, string) (db.LeaderElection, error)
}

func (f *fakeElectionQueries) CreateOrUpdateController(context.Context, string) (db.Controller, error) {
	return db.Controller{}, f.heartbeatErr
}

func (f *fakeElectionQueries) TryBecomeLeader(ctx context.Context, leaderID string) (db.LeaderElection, error) {
	if f.tryBecomeLeader != nil {
		return f.tryBecomeLeader(ctx, leaderID)
	}
	return db.LeaderElection{LeaderID: leaderID}, nil
}
