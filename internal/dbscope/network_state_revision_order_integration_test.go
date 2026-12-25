//go:build integration

package dbscope

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
)

const (
	revisionWriters            = 16
	revisionWritesPerWriter    = 60
	revisionReaders            = 4
	revisionTestServers        = 6
	foreignKeyViolationState   = "23503"
	lockNotAvailableState      = "55P03"
	deadlockDetectedState      = "40P01"
	revisionTestNetworkName    = "revision-order"
	deletedNetworkName         = "deleted-while-written"
	revisionTestMaxConnections = 32
)

type revisionWrite func(ctx context.Context, pool *pgxpool.Pool, fixture *revisionFixture, random *rand.Rand) (takesRevision bool, err error)

type revisionFixture struct {
	network           pgtype.UUID
	blueprint         pgtype.UUID
	group             pgtype.UUID
	persistentServer  pgtype.UUID
	servers           []pgtype.UUID
	nextNumericalID   atomic.Int32
	createdServerIDs  chan pgtype.UUID
	revisionAfterSeed int64
}

// Each write runs one of the controller's write shapes: single statements
// outside a transaction, and transactions that lock rows before they write.
var revisionWrites = []revisionWrite{
	writeServerStateWithoutTransaction,
	writeServerPropertiesAfterLockingServer,
	writeTwoServersAfterLockingBoth,
	writeGroupThenServerAfterLockingGroup,
	writeBlueprintThenGroupAfterLockingBlueprint,
	writeNewServer,
	deleteCreatedServer,
	writePersistentServerAndItsServer,
}

func TestConcurrentWritersCommitRevisionsInOrder(t *testing.T) {
	pool := newRevisionTestPool(t)
	fixture := seedRevisionFixture(t, pool, revisionTestNetworkName)
	ctx := t.Context()

	var expectedRevisions atomic.Int64
	expectedRevisions.Store(fixture.revisionAfterSeed)
	writersDone := make(chan struct{})
	readers, readerCtx := errgroup.WithContext(ctx)
	for range revisionReaders {
		readers.Go(func() error {
			return checkVisibleRevisionsHaveNoGaps(readerCtx, pool, fixture.network, writersDone)
		})
	}

	writers, writerCtx := errgroup.WithContext(ctx)
	for writer := range revisionWriters {
		writers.Go(func() error {
			random := rand.New(rand.NewPCG(uint64(writer), 1))
			for range revisionWritesPerWriter {
				write := revisionWrites[random.IntN(len(revisionWrites))]
				takesRevision, err := write(writerCtx, pool, fixture, random)
				if err != nil {
					return err
				}
				if takesRevision {
					expectedRevisions.Add(1)
				}
			}
			return nil
		})
	}
	writeErr := writers.Wait()
	close(writersDone)
	readErr := readers.Wait()

	require.NoError(t, writeErr, "no writer may fail, deadlock or hit a serialization failure")
	require.NoError(t, readErr)
	finalRevision := readRevision(t, pool, fixture.network)
	require.Equal(t, expectedRevisions.Load(), finalRevision,
		"every transaction that changed a row takes exactly one revision, and only those do")
	require.Equal(t, listRevisionsUpTo(finalRevision), readChangeRevisions(ctx, t, pool, fixture.network))
}

func TestSavingAnUnchangedCloudAPIVersionTakesNoRevision(t *testing.T) {
	pool := newRevisionTestPool(t)
	fixture := seedRevisionFixture(t, pool, "unchanged-version")
	queries := NewNetworkQueries(pool, fixture.network)
	require.NoError(t, queries.UpdateServerCloudAPIVersion(t.Context(), fixture.servers[0], "0.1.0-platform.67"))
	revisionAfterFirstSave := readRevision(t, pool, fixture.network)

	require.NoError(t, queries.UpdateServerCloudAPIVersion(t.Context(), fixture.servers[0], "0.1.0-platform.67"))

	require.Equal(t, revisionAfterFirstSave, readRevision(t, pool, fixture.network))
}

func TestNetworkDeleteWhileWritersCommitLeavesNoStateRows(t *testing.T) {
	pool := newRevisionTestPool(t)
	fixture := seedRevisionFixture(t, pool, deletedNetworkName)
	ctx := t.Context()

	var finishedWrites atomic.Int64
	writers, writerCtx := errgroup.WithContext(ctx)
	for writer := range revisionWriters {
		writers.Go(func() error {
			random := rand.New(rand.NewPCG(uint64(writer), 2))
			for range revisionWritesPerWriter {
				write := revisionWrites[random.IntN(len(revisionWrites))]
				_, err := write(writerCtx, pool, fixture, random)
				if err != nil && !isExpectedErrorAfterNetworkDelete(err) {
					return err
				}
				finishedWrites.Add(1)
			}
			return nil
		})
	}
	for finishedWrites.Load() < revisionWriters*revisionWritesPerWriter/4 && writerCtx.Err() == nil {
		runtime.Gosched()
	}

	deleteErr := deleteNetworkRetryingSweeps(ctx, pool, fixture.network)
	writeErr := writers.Wait()

	require.NoError(t, deleteErr)
	require.NoError(t, writeErr, "writers may fail only because their network is deleted")
	for _, table := range []string{"network_state_revisions", "network_state_relayed_revisions", "network_state_changes"} {
		var rows int
		err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE mc_network_id = $1", fixture.network).Scan(&rows)
		require.NoError(t, err)
		require.Zero(t, rows, "%s keeps rows of the deleted network", table)
	}
}

func TestWriterCommitDuringANetworkDeleteFailsAtOnce(t *testing.T) {
	pool := newRevisionTestPool(t)
	fixture := seedRevisionFixture(t, pool, deletedNetworkName)
	ctx := t.Context()
	deleting, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = deleting.Rollback(context.WithoutCancel(ctx)) })
	_, err = NewNetworkQueries(deleting, fixture.network).GetNetworkForUpdate(ctx)
	require.NoError(t, err)

	// Waiting for the delete would make this run into the timeout instead.
	writeCtx, cancelWrite := context.WithTimeout(ctx, 5*time.Second)
	defer cancelWrite()
	writeErr := NewNetworkQueries(pool, fixture.network).UpdateServerState(writeCtx, fixture.servers[0], "INGAME")

	require.True(t, hasSQLState(writeErr, lockNotAvailableState), "got %v", writeErr)
	require.Equal(t, fixture.revisionAfterSeed, readRevision(t, pool, fixture.network),
		"the failed write takes no revision")
}

func TestWriterThatMeetsItsOwnTransactionIDInAStoredRevisionTakesTheNext(t *testing.T) {
	pool := newRevisionTestPool(t)
	fixture := seedRevisionFixture(t, pool, revisionTestNetworkName)
	ctx := t.Context()

	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Stands in for a row restored from a dump into a new cluster, which
		// hands out the stored transaction id again.
		if _, err := tx.Exec(ctx, `UPDATE network_state_revisions
			SET revision_xact_id = pg_current_xact_id(),
				revision_transaction_started_at = transaction_timestamp() - interval '1 day'
			WHERE mc_network_id = $1`, fixture.network); err != nil {
			return err
		}
		return NewNetworkQueries(tx, fixture.network).UpdateServerState(ctx, fixture.servers[0], "INGAME")
	})

	require.NoError(t, err)
	require.Equal(t, fixture.revisionAfterSeed+1, readRevision(t, pool, fixture.network))
	require.Equal(t, listRevisionsUpTo(fixture.revisionAfterSeed+1), readChangeRevisions(ctx, t, pool, fixture.network))
}

func TestWriterOfOneNetworkDoesNotWaitForAWriterOfAnotherHoldingItsRevision(t *testing.T) {
	pool := newRevisionTestPool(t)
	holding := seedRevisionFixture(t, pool, "holds-its-revision")
	writing := seedRevisionFixture(t, pool, "writes-meanwhile")
	ctx := t.Context()
	holdingTx, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = holdingTx.Rollback(context.WithoutCancel(ctx)) })
	require.NoError(t, NewNetworkQueries(holdingTx, holding.network).UpdateServerState(ctx, holding.servers[0], "INGAME"))
	// Runs the deferred revision triggers now, so the transaction holds its
	// revision as it does inside its commit.
	_, err = holdingTx.Exec(ctx, `SET CONSTRAINTS ALL IMMEDIATE`)
	require.NoError(t, err)

	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Any wait for a lock fails the write instead of passing slowly.
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '200ms'`); err != nil {
			return err
		}
		return NewNetworkQueries(tx, writing.network).UpdateServerState(ctx, writing.servers[0], "INGAME")
	})
	require.NoError(t, err, "the write waited for the other network's open transaction")
	revisionOfTheWrite := readRevision(t, pool, writing.network)
	require.NoError(t, holdingTx.Commit(ctx))

	require.Equal(t, writing.revisionAfterSeed+1, revisionOfTheWrite)
	require.Equal(t, holding.revisionAfterSeed+1, readRevision(t, pool, holding.network))
}

func TestTransactionRecordsAllOrNoneOfItsChangesWhenItsNetworkTurnsActiveOrInactiveMeanwhile(t *testing.T) {
	const freshKeepAlive = `UPDATE serverhosts SET last_keep_alive = now() WHERE mc_network_id = $1`
	const staleKeepAlive = `UPDATE serverhosts SET last_keep_alive = now() - interval '2 minutes' WHERE mc_network_id = $1`
	tests := []struct {
		name            string
		keepAliveBefore string
		keepAliveAfter  string
		wantRecorded    bool
	}{
		{name: "active, then inactive", keepAliveBefore: freshKeepAlive, keepAliveAfter: staleKeepAlive, wantRecorded: true},
		{name: "inactive, then active", keepAliveBefore: staleKeepAlive, keepAliveAfter: freshKeepAlive, wantRecorded: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pool := newRevisionTestPool(t)
			fixture := seedRevisionFixture(t, pool, revisionTestNetworkName)
			ctx := t.Context()
			_, err := pool.Exec(ctx, test.keepAliveBefore, fixture.network)
			require.NoError(t, err)

			err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				queries := NewNetworkQueries(tx, fixture.network)
				if err := queries.UpdateServerState(ctx, fixture.servers[0], "INGAME"); err != nil {
					return err
				}
				// Runs the trigger for the first change now, before the
				// keep-alive changes.
				if _, err := tx.Exec(ctx, `SET CONSTRAINTS ALL IMMEDIATE`); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, test.keepAliveAfter, fixture.network); err != nil {
					return err
				}
				return queries.UpdateServerState(ctx, fixture.servers[1], "INGAME")
			})

			require.NoError(t, err)
			revision := fixture.revisionAfterSeed + 1
			require.Equal(t, revision, readRevision(t, pool, fixture.network))
			rows, err := pool.Query(ctx, `SELECT entity_id FROM network_state_changes
				WHERE mc_network_id = $1 AND revision = $2 ORDER BY entity_id`, fixture.network, revision)
			require.NoError(t, err)
			recordedServers, err := pgx.CollectRows(rows, pgx.RowTo[pgtype.UUID])
			require.NoError(t, err)
			if test.wantRecorded {
				require.ElementsMatch(t, fixture.servers[:2], recordedServers)
			} else {
				require.Empty(t, recordedServers)
			}
		})
	}
}

// checkVisibleRevisionsHaveNoGaps reads the revision and the change log in
// one snapshot until the writers are done: a reader that sees revision N must
// see an entry for every revision up to N, and the revision never goes back.
func checkVisibleRevisionsHaveNoGaps(
	ctx context.Context,
	pool *pgxpool.Pool,
	networkID pgtype.UUID,
	writersDone <-chan struct{},
) error {
	var previousRevision int64
	for {
		select {
		case <-writersDone:
			return nil
		default:
		}
		var revision int64
		var changeRevisions []int64
		err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			head, err := db.New(tx).GetNetworkStateHead(ctx, networkID)
			if err != nil {
				return err
			}
			revision = head.Revision
			changeRevisions, err = queryChangeRevisions(ctx, tx, networkID)
			return err
		})
		if err != nil {
			return err
		}
		if revision < previousRevision {
			return fmt.Errorf("revision went back from %d to %d", previousRevision, revision)
		}
		if !slices.Equal(changeRevisions, listRevisionsUpTo(revision)) {
			return fmt.Errorf("at revision %d the change log holds revisions %v", revision, changeRevisions)
		}
		previousRevision = revision
	}
}

func writeServerStateWithoutTransaction(ctx context.Context, pool *pgxpool.Pool, fixture *revisionFixture, random *rand.Rand) (bool, error) {
	server := fixture.servers[random.IntN(len(fixture.servers))]
	states := []string{"STARTING", "AVAILABLE", "INGAME"}
	err := NewNetworkQueries(pool, fixture.network).UpdateServerState(ctx, server, states[random.IntN(len(states))])
	return true, err
}

func writeServerPropertiesAfterLockingServer(ctx context.Context, pool *pgxpool.Pool, fixture *revisionFixture, random *rand.Rand) (bool, error) {
	server := fixture.servers[random.IntN(len(fixture.servers))]
	properties := fmt.Appendf(nil, `{"write":%d}`, random.Int64())
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		queries := NewNetworkQueries(tx, fixture.network)
		if _, err := queries.GetServerForUpdate(ctx, server); err != nil {
			return err
		}
		return queries.UpdateServerProperties(ctx, server, properties)
	})
	return true, err
}

func writeTwoServersAfterLockingBoth(ctx context.Context, pool *pgxpool.Pool, fixture *revisionFixture, random *rand.Rand) (bool, error) {
	first := random.IntN(len(fixture.servers))
	second := (first + 1 + random.IntN(len(fixture.servers)-1)) % len(fixture.servers)
	locked := []pgtype.UUID{fixture.servers[min(first, second)], fixture.servers[max(first, second)]}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		queries := NewNetworkQueries(tx, fixture.network)
		for _, server := range locked {
			if _, err := queries.GetServerForUpdate(ctx, server); err != nil {
				return err
			}
		}
		for _, server := range locked {
			if err := queries.UpdateServerState(ctx, server, "AVAILABLE"); err != nil {
				return err
			}
		}
		return nil
	})
	return true, err
}

func writeGroupThenServerAfterLockingGroup(ctx context.Context, pool *pgxpool.Pool, fixture *revisionFixture, random *rand.Rand) (bool, error) {
	server := fixture.servers[random.IntN(len(fixture.servers))]
	properties := fmt.Appendf(nil, `{"group_write":%d}`, random.Int64())
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		queries := NewNetworkQueries(tx, fixture.network)
		if _, err := queries.GetServerGroupForUpdate(ctx, fixture.group); err != nil {
			return err
		}
		if _, err := queries.UpdateServerGroupProperties(ctx, fixture.group, properties); err != nil {
			return err
		}
		return queries.UpdateServerState(ctx, server, "INGAME")
	})
	return true, err
}

func writeBlueprintThenGroupAfterLockingBlueprint(ctx context.Context, pool *pgxpool.Pool, fixture *revisionFixture, random *rand.Rand) (bool, error) {
	version := fmt.Sprintf("1.21.%d", random.IntN(1000))
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		queries := NewNetworkQueries(tx, fixture.network)
		if _, err := queries.GetBlueprintForUpdate(ctx, fixture.blueprint); err != nil {
			return err
		}
		if _, err := queries.PatchBlueprint(ctx, db.PatchBlueprintByNetworkParams{
			ID:               fixture.blueprint,
			MinecraftVersion: version,
		}); err != nil {
			return err
		}
		_, err := queries.UpdateServerGroupProperties(ctx, fixture.group, []byte(`{"blueprint_changed":true}`))
		return err
	})
	return true, err
}

func writeNewServer(ctx context.Context, pool *pgxpool.Pool, fixture *revisionFixture, _ *rand.Rand) (bool, error) {
	server, err := db.New(pool).CreateServer(ctx, db.CreateServerParams{
		McNetworkID:   fixture.network,
		ServerGroupID: fixture.group,
		NumericalID:   fixture.nextNumericalID.Add(1),
		MinMemory:     512,
		MaxMemory:     1024,
		MaxPlayers:    20,
		Properties:    []byte(`{}`),
		State:         "QUEUED",
	})
	if err != nil {
		return true, err
	}
	select {
	case fixture.createdServerIDs <- server.ID:
	default:
	}
	return true, nil
}

func deleteCreatedServer(ctx context.Context, pool *pgxpool.Pool, fixture *revisionFixture, _ *rand.Rand) (bool, error) {
	select {
	case server := <-fixture.createdServerIDs:
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			queries := NewNetworkQueries(tx, fixture.network)
			if _, err := queries.GetServerForUpdate(ctx, server); err != nil {
				return err
			}
			return queries.DeleteServer(ctx, server)
		})
		return true, err
	default:
		return false, nil
	}
}

func writePersistentServerAndItsServer(ctx context.Context, pool *pgxpool.Pool, fixture *revisionFixture, random *rand.Rand) (bool, error) {
	properties := fmt.Appendf(nil, `{"persistent_write":%d}`, random.Int64())
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		queries := NewNetworkQueries(tx, fixture.network)
		if _, err := queries.GetPersistentServerForUpdate(ctx, fixture.persistentServer); err != nil {
			return err
		}
		if _, err := queries.UpdatePersistentServerProperties(ctx, fixture.persistentServer, properties); err != nil {
			return err
		}
		server, err := queries.GetServerForPersistentServer(ctx, fixture.persistentServer)
		if err != nil {
			return err
		}
		return queries.UpdateServerState(ctx, server.ID, "AVAILABLE")
	})
	return true, err
}

// deleteNetworkRetryingSweeps retries the delete until it commits or ctx
// ends. A server inserted during the sweep fails the delete of its group, and
// the delete can deadlock with these writers, also without the revision
// trigger. The retries end because the writers stop after a fixed number of
// writes, so in the end a sweep meets no new row and no writer to deadlock
// with.
func deleteNetworkRetryingSweeps(ctx context.Context, pool *pgxpool.Pool, networkID pgtype.UUID) error {
	for {
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			return NewNetworkQueries(tx, networkID).DeleteNetworkCascade(ctx)
		})
		if !errors.Is(err, ErrNetworkRowsSweep) && !hasSQLState(err, deadlockDetectedState) {
			return err
		}
	}
}

// isExpectedErrorAfterNetworkDelete reports the errors of a writer whose
// network is deleted while it writes: its rows are gone, a row it inserts
// references a deleted row, its commit meets the delete's network lock, or it
// deadlocks with the delete, as it does without the revision trigger.
func isExpectedErrorAfterNetworkDelete(err error) bool {
	return errors.Is(err, pgx.ErrNoRows) ||
		hasSQLState(err, foreignKeyViolationState) ||
		hasSQLState(err, lockNotAvailableState) ||
		hasSQLState(err, deadlockDetectedState)
}

func hasSQLState(err error, state string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == state
}

func newRevisionTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	database, cleanup, err := integrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })

	config, err := pgxpool.ParseConfig(database.URL())
	require.NoError(t, err)
	config.MaxConns = revisionTestMaxConnections
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return pool
}

// seedRevisionFixture creates a network with a blueprint, a group with
// servers, and a persistent server with its server, in one transaction.
func seedRevisionFixture(t *testing.T, pool *pgxpool.Pool, networkName string) *revisionFixture {
	t.Helper()
	ctx := t.Context()
	fixture := &revisionFixture{createdServerIDs: make(chan pgtype.UUID, 64)}
	fixture.nextNumericalID.Store(revisionTestServers)
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO mc_networks (name) VALUES ($1) RETURNING id`, networkName).Scan(&fixture.network); err != nil {
			return err
		}
		// A serverhost that keeps alive makes the network record its changes.
		if _, err := tx.Exec(ctx, `INSERT INTO serverhosts
			(mc_network_id, host_name, maximum_memory, serverhost_gateway_slug)
			VALUES ($1, 'host', 8192, 'host')`, fixture.network); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO blueprints
			(mc_network_id, name, configurator, minecraft_version, server_url, server_software, software_version)
			VALUES ($1, 'paper', 'PAPER', '1.21', 'https://example.invalid/paper.jar', 'PAPER', '1')
			RETURNING id`, fixture.network).Scan(&fixture.blueprint); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO server_groups
			(mc_network_id, name, type, min_memory, max_memory, max_players, deployment_strategy, source_type, blueprint_id)
			VALUES ($1, 'lobby', 'SERVER', 512, 1024, 20, 'RECREATE', 'blueprint', $2)
			RETURNING id`, fixture.network, fixture.blueprint).Scan(&fixture.group); err != nil {
			return err
		}
		for numericalID := range revisionTestServers {
			var server pgtype.UUID
			if err := tx.QueryRow(ctx, `INSERT INTO servers
				(mc_network_id, server_group_id, numerical_id, min_memory, max_memory, max_players, state)
				VALUES ($1, $2, $3, 512, 1024, 20, 'AVAILABLE')
				RETURNING id`, fixture.network, fixture.group, numericalID+1).Scan(&server); err != nil {
				return err
			}
			fixture.servers = append(fixture.servers, server)
		}
		if err := tx.QueryRow(ctx, `INSERT INTO persistent_servers
			(mc_network_id, name, type, min_memory, max_memory, max_players, source_type, image)
			VALUES ($1, 'survival', 'SERVER', 1024, 2048, 50, 'image', 'survival:latest')
			RETURNING id`, fixture.network).Scan(&fixture.persistentServer); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO servers
			(mc_network_id, persistent_server_id, numerical_id, min_memory, max_memory, max_players, state)
			VALUES ($1, $2, 1, 1024, 2048, 50, 'AVAILABLE')`, fixture.network, fixture.persistentServer)
		return err
	})
	require.NoError(t, err)
	fixture.revisionAfterSeed = readRevision(t, pool, fixture.network)
	require.Equal(t, int64(1), fixture.revisionAfterSeed, "the seeding transaction takes one revision")
	return fixture
}

func readRevision(t *testing.T, pool *pgxpool.Pool, networkID pgtype.UUID) int64 {
	t.Helper()
	head, err := db.New(pool).GetNetworkStateHead(t.Context(), networkID)
	require.NoError(t, err)
	return head.Revision
}

func readChangeRevisions(ctx context.Context, t *testing.T, pool *pgxpool.Pool, networkID pgtype.UUID) []int64 {
	t.Helper()
	revisions, err := queryChangeRevisions(ctx, pool, networkID)
	require.NoError(t, err)
	return revisions
}

func queryChangeRevisions(ctx context.Context, database revisionQuerier, networkID pgtype.UUID) ([]int64, error) {
	rows, err := database.Query(ctx,
		`SELECT DISTINCT revision FROM network_state_changes WHERE mc_network_id = $1 ORDER BY revision`, networkID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

type revisionQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func listRevisionsUpTo(through int64) []int64 {
	revisions := make([]int64, 0, through)
	for revision := int64(1); revision <= through; revision++ {
		revisions = append(revisions, revision)
	}
	return revisions
}
