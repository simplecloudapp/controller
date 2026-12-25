//go:build integration

package networkstate_test

import (
	"context"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/networkstate"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// groupReadBlockingDatabase holds the first read of server group rows in its
// transactions until release is closed. By then that transaction has taken
// its snapshot, at its first statement.
type groupReadBlockingDatabase struct {
	*pgxpool.Pool
	firstEntered chan struct{}
	release      chan struct{}
	groupReads   atomic.Int32
}

func newGroupReadBlockingDatabase(pool *pgxpool.Pool) *groupReadBlockingDatabase {
	return &groupReadBlockingDatabase{Pool: pool, firstEntered: make(chan struct{}), release: make(chan struct{})}
}

func (d *groupReadBlockingDatabase) BeginTx(ctx context.Context, options pgx.TxOptions) (pgx.Tx, error) {
	tx, err := d.Pool.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	return &groupReadBlockingTx{Tx: tx, database: d}, nil
}

type groupReadBlockingTx struct {
	pgx.Tx
	database *groupReadBlockingDatabase
}

func (tx *groupReadBlockingTx) Query(ctx context.Context, sql string, arguments ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "FROM server_groups") && tx.database.groupReads.Add(1) == 1 {
		close(tx.database.firstEntered)
		<-tx.database.release
	}
	return tx.Tx.Query(ctx, sql, arguments...)
}

func TestSnapshotRequestNeverJoinsALoadOfAnOlderRevision(t *testing.T) {
	fixture := newRelayTest(t)
	writer := newRandomWriter(fixture.pool, fixture.networkID, 0)
	_, err := writer.createGroupWithServer(t.Context())
	require.NoError(t, err)
	database := newGroupReadBlockingDatabase(fixture.pool)
	releaseOlderLoad := sync.OnceFunc(func() { close(database.release) })
	// Registered after the pool's cleanup, so it runs first: a failed test
	// must not leave the older load holding a connection the pool waits for.
	t.Cleanup(releaseOlderLoad)
	loader := networkstate.NewNetworkStateLoader(database, fixture.metrics, time.Now)

	type loaded struct {
		state *pb.NetworkState
		err   error
	}
	olderLoad := make(chan loaded, 1)
	go func() {
		state, err := loader.Load(t.Context(), fixture.networkID)
		olderLoad <- loaded{state: state, err: err}
	}()
	<-database.firstEntered
	_, err = writer.createGroupWithServer(t.Context())
	require.NoError(t, err)

	newerLoad := make(chan loaded, 1)
	go func() {
		state, err := loader.Load(t.Context(), fixture.networkID)
		newerLoad <- loaded{state: state, err: err}
	}()
	var newer loaded
	select {
	case newer = <-newerLoad:
	case <-time.After(10 * time.Second):
		t.Fatal("the newer request waits for the load of the older revision")
	}
	releaseOlderLoad()
	older := <-olderLoad

	require.NoError(t, newer.err)
	require.NoError(t, older.err)
	require.Greater(t, newer.state.GetRevision(), older.state.GetRevision(),
		"the request that arrived after the write got a snapshot that holds it, while the older load was still running")
	require.Len(t, newer.state.GetServerGroups(), 2)
	require.Len(t, older.state.GetServerGroups(), 1)
}

// blockingBeginDatabase holds the first transaction of a load until release
// is closed, before the load's first query, and counts the head reads that
// run outside a transaction.
type blockingBeginDatabase struct {
	*pgxpool.Pool
	beginEntered chan struct{}
	release      chan struct{}
	begins       atomic.Int32
	headReads    atomic.Int32
}

func (d *blockingBeginDatabase) BeginTx(ctx context.Context, options pgx.TxOptions) (pgx.Tx, error) {
	if d.begins.Add(1) == 1 {
		close(d.beginEntered)
		<-d.release
	}
	return d.Pool.BeginTx(ctx, options)
}

func (d *blockingBeginDatabase) QueryRow(ctx context.Context, sql string, arguments ...any) pgx.Row {
	if strings.Contains(sql, "GetNetworkStateHead") {
		d.headReads.Add(1)
	}
	return d.Pool.QueryRow(ctx, sql, arguments...)
}

func TestSharedSnapshotLoadSurvivesTheRequestThatStartedIt(t *testing.T) {
	fixture := newRelayTest(t)
	_, err := newRandomWriter(fixture.pool, fixture.networkID, 0).createGroupWithServer(t.Context())
	require.NoError(t, err)

	// The second request can reach the load only after it was released; such
	// an attempt proves nothing, so the test retries until one joined.
	const attempts = 20
	for range attempts {
		attempt := startLoadThenLeaveIt(t, fixture)
		if !attempt.joined {
			continue
		}
		require.NoError(t, attempt.waitingErr, "a request that waits for a load must not fail because the request that started it went away")
		require.Equal(t, 1, attempt.waitingGroups)
		return
	}
	t.Fatalf("the second request joined the load in none of %d attempts", attempts)
}

type sharedLoadAttempt struct {
	// joined reports whether the second request waited for the first one's
	// load instead of loading itself.
	joined        bool
	waitingErr    error
	waitingGroups int
}

// startLoadThenLeaveIt starts a load, lets a second request read the same
// head, cancels the first request and releases the load.
func startLoadThenLeaveIt(t *testing.T, fixture *relayTest) sharedLoadAttempt {
	t.Helper()
	database := &blockingBeginDatabase{Pool: fixture.pool, beginEntered: make(chan struct{}), release: make(chan struct{})}
	releaseLoad := sync.OnceFunc(func() { close(database.release) })
	t.Cleanup(releaseLoad)
	loader := networkstate.NewNetworkStateLoader(database, fixture.metrics, time.Now)
	firstRequestCtx, cancelFirstRequest := context.WithCancel(t.Context())
	defer cancelFirstRequest()

	firstLoadDone := make(chan struct{})
	go func() {
		defer close(firstLoadDone)
		_, _ = loader.Load(firstRequestCtx, fixture.networkID)
	}()
	<-database.beginEntered
	var waitingState *pb.NetworkState
	var waitingErr error
	waitingLoadDone := make(chan struct{})
	go func() {
		defer close(waitingLoadDone)
		waitingState, waitingErr = loader.Load(t.Context(), fixture.networkID)
	}()
	require.Eventually(t, func() bool { return database.headReads.Load() == 2 }, 5*time.Second, time.Millisecond,
		"the second request never read its head")
	cancelFirstRequest()
	releaseLoad()
	<-waitingLoadDone
	<-firstLoadDone

	return sharedLoadAttempt{
		joined:        database.begins.Load() == 1,
		waitingErr:    waitingErr,
		waitingGroups: len(waitingState.GetServerGroups()),
	}
}

func TestSnapshotReadsItsRowsAtTheRevisionItStates(t *testing.T) {
	fixture := newRelayTest(t)
	_, err := newRandomWriter(fixture.pool, fixture.networkID, 0).createGroupWithServer(t.Context())
	require.NoError(t, err)
	database := &writeDuringReadDatabase{Pool: fixture.pool, networkID: fixture.networkID}
	loader := networkstate.NewNetworkStateLoader(database, fixture.metrics, time.Now)
	headBeforeTheWrite, err := db.New(fixture.pool).GetNetworkStateHead(t.Context(), fixture.networkID)
	require.NoError(t, err)

	state, err := loader.Load(t.Context(), fixture.networkID)

	require.NoError(t, err)
	require.True(t, database.wrote.Load(), "the snapshot read no servers")
	require.Equal(t, uint64(headBeforeTheWrite.Revision), state.GetRevision())
	require.Len(t, state.GetServers(), 1)
	require.Equal(t, "AVAILABLE", state.GetServers()[0].GetState(),
		"the snapshot holds a server row newer than its revision")
}

func TestSnapshotHoldsOnlyItsOwnNetworksRows(t *testing.T) {
	fixture := newRelayTest(t)
	ownWriter := newRandomWriter(fixture.pool, fixture.networkID, 0)
	_, err := ownWriter.createGroupWithServer(t.Context())
	require.NoError(t, err)
	var otherNetworkID pgtype.UUID
	err = fixture.pool.QueryRow(t.Context(), `INSERT INTO mc_networks (name) VALUES ('other') RETURNING id`).Scan(&otherNetworkID)
	require.NoError(t, err)
	otherWriter := newRandomWriter(fixture.pool, otherNetworkID, 1)
	_, err = otherWriter.createGroupWithServer(t.Context())
	require.NoError(t, err)
	require.NoError(t, otherWriter.createPersistentServer(t.Context(), rand.New(rand.NewPCG(1, 1))))

	state, err := fixture.loader.Load(t.Context(), fixture.networkID)

	require.NoError(t, err)
	require.Len(t, state.GetServers(), 1, "servers of another network")
	require.Len(t, state.GetServerGroups(), 1, "server groups of another network")
	require.Empty(t, state.GetPersistentServers(), "persistent servers of another network")
}

func TestARequestStopsWaitingForASharedLoadWhenItEnds(t *testing.T) {
	fixture := newRelayTest(t)
	_, err := newRandomWriter(fixture.pool, fixture.networkID, 0).createGroupWithServer(t.Context())
	require.NoError(t, err)
	database := &blockingBeginDatabase{Pool: fixture.pool, beginEntered: make(chan struct{}), release: make(chan struct{})}
	releaseLoad := sync.OnceFunc(func() { close(database.release) })
	t.Cleanup(releaseLoad)
	loader := networkstate.NewNetworkStateLoader(database, fixture.metrics, time.Now)
	firstLoadDone := make(chan struct{})
	go func() {
		defer close(firstLoadDone)
		_, _ = loader.Load(t.Context(), fixture.networkID)
	}()
	<-database.beginEntered

	waitingCtx, endWaitingRequest := context.WithCancel(t.Context())
	waitingErr := make(chan error, 1)
	go func() {
		_, err := loader.Load(waitingCtx, fixture.networkID)
		waitingErr <- err
	}()
	require.Eventually(t, func() bool { return database.headReads.Load() == 2 }, 5*time.Second, time.Millisecond,
		"the waiting request never read its head")
	endWaitingRequest()

	select {
	case err := <-waitingErr:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("the request kept waiting for the shared load after it ended")
	}
	releaseLoad()
	<-firstLoadDone
}
