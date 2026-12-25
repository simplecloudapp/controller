//go:build integration

package election

import (
	"context"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"controller-v2/internal/db"
	"controller-v2/internal/logger"
	"controller-v2/internal/testsupport"
)

const electionTestTimeout = 2 * time.Minute

var electionTestEnvironment *testsupport.Environment

type electionFixture struct {
	database         *testsupport.Database
	connectionString string
}

type electionCandidate struct {
	election *LeaderElection
	pool     *pgxpool.Pool
}

type persistedElectionState struct {
	leaderID          string
	leaseExpires      time.Time
	leaderTransitions int32
}

func TestMain(m *testing.M) {
	logger.InitializeWithWriter("error", io.Discard)

	ctx, cancel := context.WithTimeout(context.Background(), electionTestTimeout)
	environment, err := testsupport.Start(ctx)
	cancel()
	if err != nil {
		fmt.Fprintf(os.Stderr, "start election integration environment: %v\n", err)
		os.Exit(1)
	}
	electionTestEnvironment = environment

	code := m.Run()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 30*time.Second)
	if err := environment.Close(closeCtx); err != nil {
		fmt.Fprintf(os.Stderr, "close election integration environment: %v\n", err)
		code = 1
	}
	closeCancel()
	os.Exit(code)
}

func TestConcurrentCandidatesElectExactlyOneLeader(t *testing.T) {
	fixture := newElectionFixture(t)
	candidates := newElectionCandidates(t, fixture, "candidate", 8)

	runConcurrentElections(t, candidates)

	leaders := leaderCandidates(candidates)
	require.Len(t, leaders, 1, "concurrent candidates must elect exactly one in-memory leader")
	state := fixture.persistedState(t)
	assert.Equal(t, leaders[0].currentControllerID, state.leaderID,
		"the persisted leader must match the sole elected instance")
	assert.Equal(t, int32(1), state.leaderTransitions,
		"the initial election must record exactly one leader transition")
}

func TestExpiredLeaseYieldsExactlyOneSuccessor(t *testing.T) {
	fixture := newElectionFixture(t)
	incumbent := fixture.newCandidate(t, "incumbent")
	require.NoError(t, incumbent.election.tryElection(t.Context()),
		"the initial candidate must acquire leadership")
	require.True(t, incumbent.election.IsLeader(), "the initial candidate must become leader")

	fixture.expireLease(t)
	successors := newElectionCandidates(t, fixture, "successor", 8)
	runConcurrentElections(t, successors)

	leaders := leaderCandidates(successors)
	require.Len(t, leaders, 1, "an expired lease must yield exactly one successor")
	state := fixture.persistedState(t)
	assert.Equal(t, leaders[0].currentControllerID, state.leaderID,
		"the persisted leader must match the sole successor")
	assert.Equal(t, int32(2), state.leaderTransitions,
		"electing a successor must add exactly one transition")
}

func TestIncumbentRenewsWithoutIncrementingLeaderTransitions(t *testing.T) {
	fixture := newElectionFixture(t)
	incumbent := fixture.newCandidate(t, "incumbent")

	require.NoError(t, incumbent.election.tryElection(t.Context()),
		"the candidate must acquire leadership")
	firstState := fixture.persistedState(t)
	require.NoError(t, incumbent.election.tryElection(t.Context()),
		"the incumbent must renew its lease")
	renewedState := fixture.persistedState(t)

	assert.True(t, incumbent.election.IsLeader(), "the incumbent must remain leader after renewal")
	assert.Equal(t, firstState.leaderID, renewedState.leaderID,
		"lease renewal must preserve the incumbent")
	assert.Equal(t, firstState.leaderTransitions, renewedState.leaderTransitions,
		"lease renewal must not increment leader transitions")
	assert.False(t, renewedState.leaseExpires.Before(firstState.leaseExpires),
		"lease renewal must not shorten the incumbent's lease")
}

func TestDelayedTransactionUsesStatementExecutionTime(t *testing.T) {
	fixture := newElectionFixture(t)
	pool, ok := fixture.database.DB().(*pgxpool.Pool)
	require.True(t, ok, "the cloned database must expose its pgx pool")
	tx, err := pool.Begin(t.Context())
	require.NoError(t, err, "begin election transaction")
	defer func() {
		assert.NoError(t, tx.Rollback(t.Context()), "roll back election transaction")
	}()

	var transactionStartedAt time.Time
	require.NoError(t, tx.QueryRow(t.Context(), "SELECT NOW()").Scan(&transactionStartedAt),
		"read the database transaction time")
	_, err = tx.Exec(t.Context(), `
		UPDATE leader_election
		SET leader_id = 'incumbent',
		    lease_expires = clock_timestamp() + INTERVAL '100 milliseconds'
		WHERE id = 1
	`)
	require.NoError(t, err, "set a lease that expires after the transaction starts")
	_, err = tx.Exec(t.Context(), "SELECT pg_sleep(0.2)")
	require.NoError(t, err, "delay the transaction until the incumbent lease expires")

	state, err := db.New(tx).TryBecomeLeader(t.Context(), "database-clock-candidate")
	require.NoError(t, err, "acquire leadership after the incumbent lease expires")

	assert.True(t, state.LastHeartbeat.Time.After(transactionStartedAt),
		"the heartbeat must use statement execution time, not transaction start time")
	assert.True(t, state.LeaseExpires.Time.After(transactionStartedAt.Add(30*time.Second)),
		"the lease expiry must use statement execution time, not transaction start time")
}

func TestLeaderLosesDatabaseConnectivityAndStepsDown(t *testing.T) {
	fixture := newElectionFixture(t)
	leader := fixture.newCandidate(t, "disconnecting-leader")
	require.NoError(t, leader.election.tryElection(t.Context()),
		"the candidate must acquire leadership before the outage")
	require.True(t, leader.election.IsLeader(), "the candidate must begin as leader")

	leader.pool.Close()
	err := leader.election.tryElection(t.Context())

	require.Error(t, err, "a disconnected database must make the election attempt fail")
	assert.ErrorContains(t, err, "update controller heartbeat",
		"the failure must identify the unavailable heartbeat write")
	assert.False(t, leader.election.IsLeader(),
		"a leader that cannot reach PostgreSQL must step down locally")
}

func TestLongLeaderTaskDoesNotBlockElectionUpdate(t *testing.T) {
	fixture := newElectionFixture(t)
	leader := fixture.newCandidate(t, "busy-leader")
	require.NoError(t, leader.election.tryElection(t.Context()),
		"the candidate must acquire leadership before running leader work")

	callbackStarted := make(chan struct{})
	releaseCallback := make(chan struct{})
	callbackResult := make(chan bool, 1)
	electionDone := make(chan struct{})
	var group errgroup.Group
	group.Go(func() error {
		callbackResult <- leader.election.TryRunAsLeader(func() {
			close(callbackStarted)
			<-releaseCallback
		})
		return nil
	})

	select {
	case <-callbackStarted:
	case <-time.After(2 * time.Second):
		close(releaseCallback)
		require.NoError(t, group.Wait(), "join the leader callback after startup failure")
		t.Fatal("the leader callback did not start")
	}

	group.Go(func() error {
		_, err := leader.election.TryElection(t.Context())
		close(electionDone)
		return err
	})
	var electionBlocked bool
	select {
	case <-electionDone:
	case <-time.After(2 * time.Second):
		electionBlocked = true
	}
	close(releaseCallback)
	require.NoError(t, group.Wait(), "join the election and leader callback")

	assert.False(t, electionBlocked,
		"a long leader callback must not block a subsequent election status update")
	assert.True(t, <-callbackResult, "the callback must run while the instance is leader")
}

func newElectionFixture(t *testing.T) *electionFixture {
	t.Helper()

	database, cleanup, err := electionTestEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err, "clone the migrated database for election isolation")
	t.Cleanup(func() {
		assert.NoError(t, cleanup(), "clean up the cloned election database")
	})

	pool, ok := database.DB().(*pgxpool.Pool)
	require.True(t, ok, "the cloned database must expose its pgx pool")
	return &electionFixture{
		database:         database,
		connectionString: pool.Config().ConnString(),
	}
}

func (f *electionFixture) newCandidate(t *testing.T, id string) electionCandidate {
	t.Helper()

	pool, err := pgxpool.New(t.Context(), f.connectionString)
	require.NoError(t, err, "open an independent connection pool for candidate %s", id)
	require.NoError(t, pool.Ping(t.Context()), "connect candidate %s to PostgreSQL", id)
	t.Cleanup(pool.Close)

	return electionCandidate{
		election: NewLeaderElection(db.New(pool), id),
		pool:     pool,
	}
}

func newElectionCandidates(
	t *testing.T,
	fixture *electionFixture,
	prefix string,
	count int,
) []electionCandidate {
	t.Helper()

	candidates := make([]electionCandidate, 0, count)
	for i := range count {
		candidates = append(candidates, fixture.newCandidate(t, fmt.Sprintf("%s-%d", prefix, i)))
	}
	return candidates
}

func runConcurrentElections(t *testing.T, candidates []electionCandidate) {
	t.Helper()

	start := make(chan struct{})
	var group errgroup.Group
	for _, candidate := range candidates {
		group.Go(func() error {
			<-start
			return candidate.election.tryElection(t.Context())
		})
	}
	close(start)
	require.NoError(t, group.Wait(), "all concurrent election attempts must complete")
}

func leaderCandidates(candidates []electionCandidate) []*LeaderElection {
	leaders := make([]*LeaderElection, 0, 1)
	for _, candidate := range candidates {
		if candidate.election.IsLeader() {
			leaders = append(leaders, candidate.election)
		}
	}
	return leaders
}

func (f *electionFixture) expireLease(t *testing.T) {
	t.Helper()

	_, err := f.database.DB().Exec(
		t.Context(),
		"UPDATE leader_election SET lease_expires = NOW() - INTERVAL '1 second' WHERE id = 1",
	)
	require.NoError(t, err, "expire the incumbent lease")
}

func (f *electionFixture) persistedState(t *testing.T) persistedElectionState {
	t.Helper()

	var state persistedElectionState
	err := f.database.DB().QueryRow(
		t.Context(),
		"SELECT leader_id, lease_expires, leader_transitions FROM leader_election WHERE id = 1",
	).Scan(&state.leaderID, &state.leaseExpires, &state.leaderTransitions)
	require.NoError(t, err, "read persisted election state")
	return state
}
