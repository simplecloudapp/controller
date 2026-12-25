//go:build integration

package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/network/assigner"
	"controller-v2/internal/testsupport"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

var leaveClusterTestEnvironment *testsupport.Environment

func TestMain(m *testing.M) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	environment, err := testsupport.Start(ctx)
	cancel()
	if err != nil {
		fmt.Fprintf(os.Stderr, "start controller integration environment: %v\n", err)
		os.Exit(1)
	}
	leaveClusterTestEnvironment = environment

	code := m.Run()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 30*time.Second)
	if err := environment.Close(closeCtx); err != nil {
		fmt.Fprintf(os.Stderr, "close controller integration environment: %v\n", err)
		code = 1
	}
	closeCancel()
	os.Exit(code)
}

const (
	stoppingControllerID = "stopping-controller"
	runningControllerID  = "running-controller"
	stoppingNetworkOne   = "00000000-0000-0000-0000-000000000001"
	stoppingNetworkTwo   = "00000000-0000-0000-0000-000000000002"
	runningNetwork       = "00000000-0000-0000-0000-000000000003"
)

func TestLeaveClusterUnassignsItsNetworksDeletesItsControllerAndAnnouncesTheLeave(t *testing.T) {
	pool := newLeaveClusterTestDatabase(t)
	seedTwoControllers(t, pool, runningControllerID)
	publisher := &recordingPublisher{}

	err := NewClusterLeaver(pool, publisher, stoppingControllerID).LeaveCluster(t.Context())

	require.NoError(t, err)
	require.Equal(t, map[string]string{
		stoppingNetworkOne: "",
		stoppingNetworkTwo: "",
		runningNetwork:     runningControllerID,
	}, readAssignments(t, pool))
	require.Equal(t, []string{runningControllerID}, readControllerIDs(t, pool))
	require.Equal(t, []publishedMessage{
		{subject: "controller.cluster.left", data: stoppingControllerID},
	}, publisher.messages)
}

func TestLeaveClusterSucceedsWhenTheAnnouncementFails(t *testing.T) {
	pool := newLeaveClusterTestDatabase(t)
	seedTwoControllers(t, pool, runningControllerID)
	publisher := &recordingPublisher{publishError: errors.New("nats unavailable")}

	err := NewClusterLeaver(pool, publisher, stoppingControllerID).LeaveCluster(t.Context())

	require.NoError(t, err)
	require.Equal(t, []string{runningControllerID}, readControllerIDs(t, pool))
}

func TestLeaveClusterExpiresTheLeaseWhenTheLeavingControllerLeads(t *testing.T) {
	pool := newLeaveClusterTestDatabase(t)
	seedTwoControllers(t, pool, stoppingControllerID)

	err := NewClusterLeaver(pool, &recordingPublisher{}, stoppingControllerID).LeaveCluster(t.Context())

	require.NoError(t, err)
	var leaseActive bool
	err = pool.QueryRow(t.Context(),
		`SELECT lease_expires > clock_timestamp() FROM leader_election WHERE id = 1`).Scan(&leaseActive)
	require.NoError(t, err)
	require.False(t, leaseActive)
}

func TestLeaveClusterKeepsTheLeaseOfAnotherLeader(t *testing.T) {
	pool := newLeaveClusterTestDatabase(t)
	seedTwoControllers(t, pool, runningControllerID)
	leaseBefore := readLeaderLease(t, pool)

	err := NewClusterLeaver(pool, &recordingPublisher{}, stoppingControllerID).LeaveCluster(t.Context())

	require.NoError(t, err)
	require.Equal(t, leaseBefore, readLeaderLease(t, pool))
}

func TestLeaveClusterAgainAfterTheControllerIsGoneSucceeds(t *testing.T) {
	pool := newLeaveClusterTestDatabase(t)
	seedTwoControllers(t, pool, runningControllerID)
	leaver := NewClusterLeaver(pool, &recordingPublisher{}, stoppingControllerID)
	require.NoError(t, leaver.LeaveCluster(t.Context()))

	err := leaver.LeaveCluster(t.Context())

	require.NoError(t, err)
	require.Equal(t, []string{runningControllerID}, readControllerIDs(t, pool))
}

func TestLeaveClusterWaitsForAnUncommittedAssignmentAndUnassignsItToo(t *testing.T) {
	pool := newLeaveClusterTestDatabase(t)
	seedTwoControllers(t, pool, runningControllerID)
	const assignedMeanwhileNetwork = "00000000-0000-0000-0000-000000000004"
	_, err := pool.Exec(t.Context(), `INSERT INTO mc_networks (id, name) VALUES ($1, 'four')`, assignedMeanwhileNetwork)
	require.NoError(t, err)
	assigning, err := pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = assigning.Rollback(context.WithoutCancel(t.Context())) })
	_, err = assigning.Exec(t.Context(),
		`UPDATE mc_networks SET assigned_controller_id = $1 WHERE id = $2`, stoppingControllerID, assignedMeanwhileNetwork)
	require.NoError(t, err)

	left := make(chan error, 1)
	go func() {
		left <- NewClusterLeaver(pool, &recordingPublisher{}, stoppingControllerID).LeaveCluster(t.Context())
	}()
	waitForALockWaiter(t, pool)
	require.NoError(t, assigning.Commit(t.Context()))

	require.NoError(t, <-left)
	require.Equal(t, "", readAssignments(t, pool)[assignedMeanwhileNetwork])
}

func TestAfterLeaveClusterTheLeaderAssignsItsNetworksAndAnotherControllerLeadsAtOnce(t *testing.T) {
	pool := newLeaveClusterTestDatabase(t)
	seedTwoControllers(t, pool, stoppingControllerID)
	_, err := pool.Exec(t.Context(), `
		INSERT INTO serverhosts (mc_network_id, host_name, maximum_memory, serverhost_gateway_slug)
		VALUES ($1, 'host-one', 8192, 'host-one'), ($2, 'host-two', 8192, 'host-two')
	`, stoppingNetworkOne, stoppingNetworkTwo)
	require.NoError(t, err)
	queries := db.New(pool)

	require.NoError(t, NewClusterLeaver(pool, &recordingPublisher{}, stoppingControllerID).LeaveCluster(t.Context()))

	leaderElection, err := queries.TryBecomeLeader(t.Context(), runningControllerID)
	require.NoError(t, err)
	err = assigner.NewControllerAssigner(queries, queries, runningControllerID).AssignNetworks(t.Context())
	require.NoError(t, err)

	require.Equal(t, runningControllerID, leaderElection.LeaderID)
	require.Equal(t, map[string]string{
		stoppingNetworkOne: runningControllerID,
		stoppingNetworkTwo: runningControllerID,
		runningNetwork:     runningControllerID,
	}, readAssignments(t, pool))
}

func waitForALockWaiter(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	require.Eventually(t, func() bool {
		var waiters int
		err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND pid <> pg_backend_pid() AND wait_event_type = 'Lock'`).Scan(&waiters)
		require.NoError(t, err)
		return waiters > 0
	}, 5*time.Second, 10*time.Millisecond, "leaving the cluster never waited for the assignment")
}

func newLeaveClusterTestDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	database, cleanup, err := leaveClusterTestEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	return database.Pool()
}

func seedTwoControllers(t *testing.T, pool *pgxpool.Pool, leaderID string) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `
		INSERT INTO controllers (id) VALUES ($1), ($2);
	`, stoppingControllerID, runningControllerID)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `
		INSERT INTO mc_networks (id, name, assigned_controller_id)
		VALUES ($1, 'one', $4), ($2, 'two', $4), ($3, 'three', $5)
	`, stoppingNetworkOne, stoppingNetworkTwo, runningNetwork, stoppingControllerID, runningControllerID)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `
		INSERT INTO leader_election (id, leader_id, lease_expires, last_heartbeat)
		VALUES (1, $1, clock_timestamp() + INTERVAL '30 seconds', clock_timestamp())
		ON CONFLICT (id) DO UPDATE
		SET leader_id = EXCLUDED.leader_id, lease_expires = EXCLUDED.lease_expires
	`, leaderID)
	require.NoError(t, err)
}

func readAssignments(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	rows, err := pool.Query(t.Context(),
		`SELECT id::text, COALESCE(assigned_controller_id, '') FROM mc_networks`)
	require.NoError(t, err)
	defer rows.Close()
	assignments := map[string]string{}
	for rows.Next() {
		var networkID, controllerID string
		require.NoError(t, rows.Scan(&networkID, &controllerID))
		assignments[networkID] = controllerID
	}
	require.NoError(t, rows.Err())
	return assignments
}

func readControllerIDs(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT id FROM controllers ORDER BY id`)
	require.NoError(t, err)
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	return ids
}

type leaderLease struct {
	leaderID     string
	leaseExpires time.Time
}

func readLeaderLease(t *testing.T, pool *pgxpool.Pool) leaderLease {
	t.Helper()
	var lease leaderLease
	err := pool.QueryRow(t.Context(), `SELECT leader_id, lease_expires FROM leader_election WHERE id = 1`).
		Scan(&lease.leaderID, &lease.leaseExpires)
	require.NoError(t, err)
	return lease
}
