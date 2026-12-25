//go:build integration

package server

import (
	"context"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// 01:00 in Berlin, inside the restart window.
var restartNight = time.Date(2026, time.December, 12, 0, 0, 0, 0, time.UTC)

// 06:00 in Berlin, the first moment after the default restart window.
var restartMorning = time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)

// 12:00 in Berlin.
var restartNoon = time.Date(2026, time.December, 12, 11, 0, 0, 0, time.UTC)

const restartSeed = `
INSERT INTO controllers (id) VALUES ('controller-1');
INSERT INTO mc_networks (id, name, assigned_controller_id) VALUES
    ('0e000000-0000-4000-8000-00000000000a', 'network-a', 'controller-1'),
    ('0e000000-0000-4000-8000-00000000000b', 'network-b', 'controller-1'),
    ('0e000000-0000-4000-8000-00000000000c', 'unassigned', NULL);
INSERT INTO serverhosts (id, mc_network_id, host_name, maximum_memory, serverhost_gateway_slug) VALUES
    ('0e000000-0000-4000-8000-0000000000a1', '0e000000-0000-4000-8000-00000000000a', 'host-a', 8192, 'host-a'),
    ('0e000000-0000-4000-8000-0000000000b1', '0e000000-0000-4000-8000-00000000000b', 'host-b', 8192, 'host-b'),
    ('0e000000-0000-4000-8000-0000000000c1', '0e000000-0000-4000-8000-00000000000c', 'host-c', 8192, 'host-c');
INSERT INTO server_groups (id, mc_network_id, name, type, min_memory, max_memory, max_players, deployment_strategy, source_type, image) VALUES
    ('0e000000-0000-4000-8000-0000000000a2', '0e000000-0000-4000-8000-00000000000a', 'proxy', 'PROXY', 512, 1024, 20, 'RECREATE', 'image', 'proxy:latest'),
    ('0e000000-0000-4000-8000-0000000000b2', '0e000000-0000-4000-8000-00000000000b', 'lobby', 'SERVER', 512, 1024, 20, 'RECREATE', 'image', 'lobby:latest'),
    ('0e000000-0000-4000-8000-0000000000c2', '0e000000-0000-4000-8000-00000000000c', 'lobby', 'SERVER', 512, 1024, 20, 'RECREATE', 'image', 'lobby:latest');`

const (
	restartNetworkA          = "0e000000-0000-4000-8000-00000000000a"
	restartNetworkB          = "0e000000-0000-4000-8000-00000000000b"
	restartUnassignedNetwork = "0e000000-0000-4000-8000-00000000000c"
)

type restartFixture struct {
	pool         *pgxpool.Pool
	metricsStore cache.MetricsStore
	dispatcher   *recordingStopRequestDispatcher
	nextServer   int
}

func TestScheduledRestartStopsOneOldEmptyServerPerNetworkAndPass(t *testing.T) {
	f := newRestartFixture(t)
	firstOldServerA := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	secondOldServerA := f.insertServer(t, restartNetworkA, util.ServerStateIngame, 30*time.Minute)
	oldServerB := f.insertServer(t, restartNetworkB, util.ServerStateAvailable, time.Hour)
	f.createRequest(t)
	newServerA := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, -time.Minute)
	for _, serverID := range []string{firstOldServerA, secondOldServerA, oldServerB, newServerA} {
		f.reportNoPlayers(t, serverID, restartNight)
	}

	f.runPass(t, clock.NewFixed(restartNight))

	require.Equal(t, [][]string{{firstOldServerA}, {oldServerB}}, f.dispatcher.calls)
	require.Equal(t, util.ServerStateStopping, f.readServerState(t, firstOldServerA))
	require.Equal(t, util.ServerStateIngame, f.readServerState(t, secondOldServerA))

	f.runPass(t, clock.NewFixed(restartNight))

	require.Equal(t, [][]string{{firstOldServerA}, {oldServerB}, {secondOldServerA}}, f.dispatcher.calls)
	require.Equal(t, util.ServerStateAvailable, f.readServerState(t, newServerA))
}

func TestScheduledRestartLeavesExcludedNetworksAlone(t *testing.T) {
	f := newRestartFixture(t)
	excludedServer := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	includedServer := f.insertServer(t, restartNetworkB, util.ServerStateAvailable, time.Hour)
	f.createRequest(t, restartNetworkA)
	f.reportNoPlayers(t, excludedServer, restartNight)
	f.reportNoPlayers(t, includedServer, restartNight)

	f.runPass(t, clock.NewFixed(restartNight))

	require.Equal(t, [][]string{{includedServer}}, f.dispatcher.calls)
	require.Equal(t, util.ServerStateAvailable, f.readServerState(t, excludedServer))
}

func TestScheduledRestartWaitsForAnExcludedServerToStopOnItsOwn(t *testing.T) {
	f := newRestartFixture(t)
	serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	requestID := f.createRequest(t, restartNetworkA)
	f.reportNoPlayers(t, serverID, restartNight)

	f.runPass(t, clock.NewFixed(restartNight))
	require.Empty(t, f.dispatcher.calls)
	require.False(t, f.isRequestComplete(t, requestID))

	f.exec(t, "UPDATE servers SET state = 'STOPPED' WHERE id = $1", serverID)
	f.insertServer(t, restartNetworkA, util.ServerStateAvailable, -time.Minute)
	f.runPass(t, clock.NewFixed(restartMorning))
	require.True(t, f.isRequestComplete(t, requestID))
}

func TestScheduledRestartWaitsThroughAHeartbeatGapAndResumesWhenTheHostReturns(t *testing.T) {
	f := newRestartFixture(t)
	serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	requestID := f.createRequest(t)
	f.exec(t, "UPDATE serverhosts SET last_keep_alive = now() - INTERVAL '59 minutes'")
	require.NoError(t, db.New(f.pool).UnassignControllersFromInactiveNetworks(t.Context()))

	f.runPass(t, clock.NewFixed(restartMorning))
	require.False(t, f.isRequestComplete(t, requestID))

	f.exec(t, "UPDATE serverhosts SET last_keep_alive = now()")
	f.exec(t, "UPDATE mc_networks SET assigned_controller_id = 'controller-1' WHERE id = $1", restartNetworkA)
	f.reportNoPlayers(t, serverID, restartNight)
	f.runPass(t, clock.NewFixed(restartNight))

	require.Equal(t, [][]string{{serverID}}, f.dispatcher.calls)
}

func TestScheduledRestartIgnoresInactiveNetworksAndStaysCompleteWhenTheyReturn(t *testing.T) {
	f := newRestartFixture(t)
	serverID := f.insertServer(t, restartUnassignedNetwork, util.ServerStateAvailable, time.Hour)
	f.exec(t, "UPDATE serverhosts SET last_keep_alive = now() - INTERVAL '1 hour'")
	requestID := f.createRequest(t)

	f.runPass(t, clock.NewFixed(restartMorning))

	require.True(t, f.isRequestComplete(t, requestID))
	require.Equal(t, util.ServerStateAvailable, f.readServerState(t, serverID))

	f.exec(t, "UPDATE serverhosts SET last_keep_alive = now()")
	f.exec(t, "UPDATE mc_networks SET assigned_controller_id = 'controller-1' WHERE id = $1", restartUnassignedNetwork)
	f.reportNoPlayers(t, serverID, restartNight)
	f.runPass(t, clock.NewFixed(restartNight))

	require.Empty(t, f.dispatcher.calls)
	require.True(t, f.isRequestComplete(t, requestID))
}

func TestScheduledRestartCountsTheWholeNetworkDuringControllerHandover(t *testing.T) {
	f := newRestartFixture(t)
	f.insertServer(t, restartUnassignedNetwork, util.ServerStateAvailable, time.Hour)
	f.exec(t, "UPDATE serverhosts SET last_keep_alive = now() - INTERVAL '1 hour'")
	f.exec(t, `INSERT INTO serverhosts (mc_network_id, host_name, maximum_memory, serverhost_gateway_slug)
		VALUES ($1, 'other', 8192, 'other')`, restartUnassignedNetwork)
	requestID := f.createRequest(t)

	f.runPass(t, clock.NewFixed(restartMorning))

	require.False(t, f.isRequestComplete(t, requestID))
}

func TestScheduledRestartRequestsCompleteIndependently(t *testing.T) {
	f := newRestartFixture(t)
	oldServerA := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	recentServerB := f.insertServer(t, restartNetworkB, util.ServerStateAvailable, 10*time.Minute)
	earlyRequest := f.createRequestWithCutoff(t, 30*time.Minute, restartNetworkA)
	lateRequest := f.createRequest(t)
	f.reportNoPlayers(t, oldServerA, restartNight)
	f.reportNoPlayers(t, recentServerB, restartNight)

	f.runPass(t, clock.NewFixed(restartNight))

	require.Equal(t, [][]string{{oldServerA}, {recentServerB}}, f.dispatcher.calls)
	require.False(t, f.isRequestComplete(t, earlyRequest), "an excluded network's old server still counts")

	f.exec(t, `DELETE FROM servers WHERE id = $1`, oldServerA)
	f.runPass(t, clock.NewFixed(restartMorning))

	require.True(t, f.isRequestComplete(t, earlyRequest))
	require.False(t, f.isRequestComplete(t, lateRequest))

	f.exec(t, `DELETE FROM servers WHERE id = $1`, recentServerB)
	f.runPass(t, clock.NewFixed(restartMorning))

	require.True(t, f.isRequestComplete(t, lateRequest))
}

func TestScheduledRestartStopsOneServerPerNetworkAcrossOverlappingRequests(t *testing.T) {
	f := newRestartFixture(t)
	firstServer := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	secondServer := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, 30*time.Minute)
	f.createRequest(t)
	f.createRequest(t)
	f.reportNoPlayers(t, firstServer, restartNight)
	f.reportNoPlayers(t, secondServer, restartNight)

	f.runPass(t, clock.NewFixed(restartNight))

	require.Equal(t, [][]string{{firstServer}}, f.dispatcher.calls)
	require.Equal(t, util.ServerStateAvailable, f.readServerState(t, secondServer))
}

func TestScheduledRestartNeedsOneRequestThatAllowsTheWholeStop(t *testing.T) {
	f := newRestartFixture(t)
	serverA := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, 10*time.Minute)
	serverB := f.insertServer(t, restartNetworkB, util.ServerStateAvailable, time.Hour)
	f.createRequest(t, restartNetworkA)
	f.createRequestWithCutoff(t, 30*time.Minute)
	f.reportNoPlayers(t, serverA, restartNight)
	f.reportNoPlayers(t, serverB, restartNight)

	f.runPass(t, clock.NewFixed(restartNight))

	require.Equal(t, [][]string{{serverB}}, f.dispatcher.calls)
	require.Equal(t, util.ServerStateAvailable, f.readServerState(t, serverA))
}

func TestScheduledRestartWaitsForConcurrentCancellationBeforeStopping(t *testing.T) {
	f := newRestartFixture(t)
	serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	requestID := f.createRequest(t)
	f.reportNoPlayers(t, serverID, restartNight)
	job := f.newScheduledRestarts(clock.NewFixed(restartNight))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tx, err := f.pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(t.Context()) }()
	_, err = tx.Exec(ctx, "UPDATE server_restart_requests SET cancelled_at = now() WHERE id = $1", requestID)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		_, err := job.RunIfDue(ctx)
		done <- err
	}()

	// Commit only once the stop has seen the open request and is waiting for its lock.
	for blocked := false; !blocked; {
		select {
		case err := <-done:
			t.Fatalf("stop pass finished before cancellation committed (err: %v)", err)
		case <-time.After(10 * time.Millisecond):
		}
		row := tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid))
		)`)
		require.NoError(t, row.Scan(&blocked))
	}
	require.NoError(t, tx.Commit(ctx))
	require.NoError(t, <-done)
	require.Empty(t, f.dispatcher.calls)
	require.Equal(t, util.ServerStateAvailable, f.readServerState(t, serverID))
}

func TestScheduledRestartKeepsStoppingForTheRequestThatWasNotCancelled(t *testing.T) {
	f := newRestartFixture(t)
	serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	cancelledRequest := f.createRequest(t)
	openRequest := f.createRequest(t)
	f.reportNoPlayers(t, serverID, restartNight)
	job := f.newScheduledRestarts(clock.NewFixed(restartNight))
	job.scopeFactory = networkscope.NewFactory(restartPreflight{
		Pool: f.pool,
		beforeRead: func() {
			f.exec(t, `UPDATE server_restart_requests SET cancelled_at = now() WHERE id = $1`, cancelledRequest)
		},
	}, nil)

	_, err := job.RunIfDue(t.Context())

	require.NoError(t, err)
	require.Equal(t, [][]string{{serverID}}, f.dispatcher.calls)
	require.Equal(t, util.ServerStateStopping, f.readServerState(t, serverID))

	f.exec(t, `DELETE FROM servers WHERE id = $1`, serverID)
	f.runPass(t, clock.NewFixed(restartMorning))

	require.True(t, f.isRequestComplete(t, openRequest))
	require.False(t, f.isRequestComplete(t, cancelledRequest))
}

func TestServerRestartRequestsRejectInvalidValues(t *testing.T) {
	for _, test := range []struct {
		name   string
		values string
	}{
		{"null excluded network", `ARRAY[NULL]::uuid[], '00:00', '06:00'`},
		{"window start without end", `'{}', '00:00', NULL`},
		{"window end without start", `'{}', NULL, '06:00'`},
		{"window start equal to end", `'{}', '03:00', '03:00'`},
		{"window end at 24:00", `'{}', '22:00', '24:00'`},
		{"window start at 24:00", `'{}', '24:00', '02:00'`},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newRestartFixture(t)

			_, err := f.pool.Exec(t.Context(), `
INSERT INTO server_restart_requests (name, cutoff, excluded_network_ids, window_start, window_end)
VALUES ('nightly', now(), `+test.values+`)`)

			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			require.Equal(t, "23514", pgErr.Code)
		})
	}
}

func TestScheduledRestartLeavesServersItCannotSafelyStop(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, f *restartFixture) string
	}{
		{
			name: "player on the server",
			prepare: func(t *testing.T, f *restartFixture) string {
				serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
				f.reportPlayers(t, serverID, 1, restartNight)
				return serverID
			},
		},
		{
			name: "no metrics",
			prepare: func(t *testing.T, f *restartFixture) string {
				return f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
			},
		},
		{
			name: "player count older than its age limit",
			prepare: func(t *testing.T, f *restartFixture) string {
				serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
				f.reportNoPlayers(t, serverID, restartNight.Add(-maxPlayerCountReceiptAge-time.Second))
				return serverID
			},
		},
		{
			name: "serverhost without a keep-alive for over a minute",
			prepare: func(t *testing.T, f *restartFixture) string {
				serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
				f.reportNoPlayers(t, serverID, restartNight)
				f.exec(t, `UPDATE serverhosts SET last_keep_alive = now() - INTERVAL '61 seconds'`)
				return serverID
			},
		},
		{
			name: "deactivated serverhost",
			prepare: func(t *testing.T, f *restartFixture) string {
				serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
				f.reportNoPlayers(t, serverID, restartNight)
				f.exec(t, `UPDATE serverhosts SET deactivated_at = now()`)
				return serverID
			},
		},
		{
			name: "network without a controller",
			prepare: func(t *testing.T, f *restartFixture) string {
				serverID := f.insertServer(t, restartUnassignedNetwork, util.ServerStateAvailable, time.Hour)
				f.reportNoPlayers(t, serverID, restartNight)
				return serverID
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newRestartFixture(t)
			serverID := test.prepare(t, f)
			requestID := f.createRequest(t)

			f.runPass(t, clock.NewFixed(restartNight))

			require.Empty(t, f.dispatcher.calls)
			require.Equal(t, util.ServerStateAvailable, f.readServerState(t, serverID))
			require.False(t, f.isRequestComplete(t, requestID))
		})
	}
}

func TestScheduledRestartStopsNothingOutsideTheWindow(t *testing.T) {
	f := newRestartFixture(t)
	serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	f.createRequest(t)
	f.reportNoPlayers(t, serverID, restartMorning)

	f.runPass(t, clock.NewFixed(restartMorning))

	require.Empty(t, f.dispatcher.calls)
	require.Equal(t, util.ServerStateAvailable, f.readServerState(t, serverID))
}

func TestScheduledRestartDoesNotStopWhenTheWindowClosesBeforeTheStop(t *testing.T) {
	f := newRestartFixture(t)
	serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	f.createRequest(t)
	lastMomentOfWindow := restartMorning.Add(-time.Millisecond)
	f.reportNoPlayers(t, serverID, lastMomentOfWindow)

	f.runPass(t, &sequenceClock{times: []time.Time{lastMomentOfWindow, restartMorning}})

	require.Empty(t, f.dispatcher.calls)
	require.Equal(t, util.ServerStateAvailable, f.readServerState(t, serverID))
}

func TestScheduledRestartStopsAroundTheClockWithoutAWindow(t *testing.T) {
	f := newRestartFixture(t)
	serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	requestID := f.createRequest(t)
	f.setRequestWindow(t, requestID, nil, nil)
	f.reportNoPlayers(t, serverID, restartNoon)

	f.runPass(t, clock.NewFixed(restartNoon))

	require.Equal(t, [][]string{{serverID}}, f.dispatcher.calls)
}

func TestScheduledRestartNeedsTheRequestThatCoversTheServerToHaveItsWindowOpen(t *testing.T) {
	f := newRestartFixture(t)
	serverA := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	serverB := f.insertServer(t, restartNetworkB, util.ServerStateAvailable, time.Hour)
	f.createRequest(t)
	noonRequest := f.createRequest(t, restartNetworkA)
	f.setRequestWindow(t, noonRequest, "11:00", "13:00")
	f.reportNoPlayers(t, serverA, restartNoon)
	f.reportNoPlayers(t, serverB, restartNoon)

	f.runPass(t, clock.NewFixed(restartNoon))

	require.Equal(t, [][]string{{serverB}}, f.dispatcher.calls)
	require.Equal(t, util.ServerStateAvailable, f.readServerState(t, serverA))
}

func TestScheduledRestartRechecksTheWindowOfTheRequestThatAllowsTheStop(t *testing.T) {
	f := newRestartFixture(t)
	serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	f.createRequest(t)
	morningRequest := f.createRequest(t, restartNetworkA)
	f.setRequestWindow(t, morningRequest, "06:00", "07:00")
	lastMomentOfWindow := restartMorning.Add(-time.Millisecond)
	f.reportNoPlayers(t, serverID, lastMomentOfWindow)

	f.runPass(t, &sequenceClock{times: []time.Time{lastMomentOfWindow, restartMorning}})

	require.Empty(t, f.dispatcher.calls)
	require.Equal(t, util.ServerStateAvailable, f.readServerState(t, serverID))
}

func TestScheduledRestartSkipsStopPreflightForBusyServers(t *testing.T) {
	f := newRestartFixture(t)
	serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	f.createRequest(t)
	f.reportPlayers(t, serverID, 1, restartNight)
	job := f.newScheduledRestarts(clock.NewFixed(restartNight))
	job.scopeFactory = networkscope.NewFactory(restartPreflight{
		Pool:       f.pool,
		beforeRead: func() { t.Fatal("loaded a busy server for stopping") },
	}, nil)

	_, err := job.RunIfDue(t.Context())

	require.NoError(t, err)
	require.Empty(t, f.dispatcher.calls)
}

func TestScheduledRestartSeesAPlayerWhoJoinedDuringStopPreflight(t *testing.T) {
	f := newRestartFixture(t)
	serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
	f.createRequest(t)
	f.reportNoPlayers(t, serverID, restartNight)
	job := f.newScheduledRestarts(clock.NewFixed(restartNight))
	job.scopeFactory = networkscope.NewFactory(restartPreflight{
		Pool:       f.pool,
		beforeRead: func() { f.reportPlayers(t, serverID, 1, restartNight) },
	}, nil)

	_, err := job.RunIfDue(t.Context())

	require.NoError(t, err)
	require.Empty(t, f.dispatcher.calls)
	require.Equal(t, util.ServerStateAvailable, f.readServerState(t, serverID))
}

type restartPreflight struct {
	*pgxpool.Pool
	beforeRead func()
}

func (p restartPreflight) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	p.beforeRead()
	return p.Pool.QueryRow(ctx, query, args...)
}

func TestScheduledRestartRechecksBeforeStopping(t *testing.T) {
	for _, test := range []struct {
		name      string
		change    string
		wantState string
	}{
		{"request cancelled", "UPDATE server_restart_requests SET cancelled_at = now()", util.ServerStateAvailable},
		{
			"network excluded",
			"UPDATE server_restart_requests SET excluded_network_ids = '{" + restartNetworkA + "}'",
			util.ServerStateAvailable,
		},
		{"server no longer running", "UPDATE servers SET state = 'STARTING'", util.ServerStateStarting},
		{"serverhost deactivated", "UPDATE serverhosts SET deactivated_at = now()", util.ServerStateAvailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newRestartFixture(t)
			serverID := f.insertServer(t, restartNetworkA, util.ServerStateAvailable, time.Hour)
			f.createRequest(t)
			f.reportNoPlayers(t, serverID, restartNight)
			job := f.newScheduledRestarts(clock.NewFixed(restartNight))
			job.scopeFactory = networkscope.NewFactory(restartPreflight{
				Pool:       f.pool,
				beforeRead: func() { f.exec(t, test.change) },
			}, nil)

			_, err := job.RunIfDue(t.Context())

			require.NoError(t, err)
			require.Empty(t, f.dispatcher.calls)
			require.Equal(t, test.wantState, f.readServerState(t, serverID))
		})
	}
}

func TestScheduledRestartWaitsForAnOldServerToFinishStarting(t *testing.T) {
	f := newRestartFixture(t)
	serverID := f.insertServer(t, restartNetworkA, util.ServerStateStarting, time.Hour)
	requestID := f.createRequest(t)
	f.reportNoPlayers(t, serverID, restartNight)

	f.runPass(t, clock.NewFixed(restartNight))

	require.False(t, f.isRequestComplete(t, requestID))
	require.Empty(t, f.dispatcher.calls)

	f.exec(t, `UPDATE servers SET state = 'AVAILABLE' WHERE id = $1`, serverID)
	f.runPass(t, clock.NewFixed(restartNight))

	require.Equal(t, [][]string{{serverID}}, f.dispatcher.calls)
}

func TestScheduledRestartCompletesOnceNoOldServerIsLeftAtAnyTimeOfDay(t *testing.T) {
	f := newRestartFixture(t)
	stoppingServer := f.insertServer(t, restartNetworkA, util.ServerStateStopping, time.Hour)
	for _, state := range []string{
		util.ServerStateQueued,
		util.ServerStatePreparing,
		util.ServerStateCleanup,
		util.ServerStateStopped,
	} {
		f.insertServer(t, restartNetworkA, state, time.Hour)
	}
	requestID := f.createRequest(t)
	f.insertServer(t, restartNetworkA, util.ServerStateAvailable, -time.Minute)

	f.runPass(t, clock.NewFixed(restartMorning))

	require.False(t, f.isRequestComplete(t, requestID), "a STOPPING server still counts")

	f.exec(t, `DELETE FROM servers WHERE id = $1`, stoppingServer)
	f.runPass(t, clock.NewFixed(restartMorning))

	require.True(t, f.isRequestComplete(t, requestID))
}

func TestScheduledRestartDoesNotCompleteACancelledRequest(t *testing.T) {
	f := newRestartFixture(t)
	requestID := f.createRequest(t)
	f.exec(t, `UPDATE server_restart_requests SET cancelled_at = now()`)

	ran, err := f.newScheduledRestarts(clock.NewFixed(restartNight)).RunIfDue(t.Context())

	require.NoError(t, err)
	require.False(t, ran)
	require.False(t, f.isRequestComplete(t, requestID))
}

func TestServerRestartWindowFollowsBerlinWallClockTime(t *testing.T) {
	f := newRestartFixture(t)
	tests := []struct {
		name   string
		start  any
		end    any
		moment time.Time
		want   bool
	}{
		{"before default window in winter", "00:00", "06:00", time.Date(2026, time.December, 11, 22, 59, 59, 0, time.UTC), false},
		{"default window opens in winter", "00:00", "06:00", time.Date(2026, time.December, 11, 23, 0, 0, 0, time.UTC), true},
		{"default window open in winter", "00:00", "06:00", time.Date(2026, time.December, 12, 4, 59, 59, 0, time.UTC), true},
		{"default window closes in winter", "00:00", "06:00", time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC), false},
		{"before default window in summer", "00:00", "06:00", time.Date(2026, time.July, 1, 21, 59, 59, 0, time.UTC), false},
		{"default window opens in summer", "00:00", "06:00", time.Date(2026, time.July, 1, 22, 0, 0, 0, time.UTC), true},
		{"default window open in summer", "00:00", "06:00", time.Date(2026, time.July, 2, 3, 59, 59, 0, time.UTC), true},
		{"default window closes in summer", "00:00", "06:00", time.Date(2026, time.July, 2, 4, 0, 0, 0, time.UTC), false},
		{"before window across midnight", "22:00", "02:00", time.Date(2026, time.December, 11, 20, 59, 59, 0, time.UTC), false},
		{"window across midnight opens", "22:00", "02:00", time.Date(2026, time.December, 11, 21, 0, 0, 0, time.UTC), true},
		{"window across midnight open after midnight", "22:00", "02:00", time.Date(2026, time.December, 12, 0, 59, 59, 0, time.UTC), true},
		{"window across midnight closes", "22:00", "02:00", time.Date(2026, time.December, 12, 1, 0, 0, 0, time.UTC), false},
		{"no window", nil, nil, time.Date(2026, time.December, 12, 11, 0, 0, 0, time.UTC), true},
		{"before skipped hour", "02:00", "03:00", time.Date(2027, time.March, 28, 0, 59, 59, 0, time.UTC), false},
		{"after skipped hour", "02:00", "03:00", time.Date(2027, time.March, 28, 1, 0, 0, 0, time.UTC), false},
		{"first of repeated hours", "02:00", "03:00", time.Date(2027, time.October, 31, 0, 30, 0, 0, time.UTC), true},
		{"second of repeated hours", "02:00", "03:00", time.Date(2027, time.October, 31, 1, 30, 0, 0, time.UTC), true},
		{"after repeated hours", "02:00", "03:00", time.Date(2027, time.October, 31, 2, 0, 0, 0, time.UTC), false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var got bool
			err := f.pool.QueryRow(t.Context(),
				`SELECT server_restart_window_contains($1::time, $2::time, $3)`, test.start, test.end, test.moment,
			).Scan(&got)
			require.NoError(t, err)
			require.Equal(t, test.want, got)
		})
	}
}

func newRestartFixture(t *testing.T) *restartFixture {
	t.Helper()
	database, cleanup, err := serverIntegrationEnvironment.CloneDatabase(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleanup()) })
	pool := database.Pool()
	_, err = pool.Exec(t.Context(), restartSeed)
	require.NoError(t, err)
	metricsStore := cache.NewMetricsStore(cache.NewMemoryStore(time.Minute, 100), 0)
	t.Cleanup(func() { require.NoError(t, metricsStore.Close()) })
	return &restartFixture{
		pool:         pool,
		metricsStore: metricsStore,
		dispatcher:   &recordingStopRequestDispatcher{},
	}
}

func (f *restartFixture) newScheduledRestarts(clock serverRestartClock) *ScheduledRestarts {
	stopService := NewStopService(f.dispatcher, noopStopMetadataStore{}, nil)
	return NewScheduledRestarts(
		db.New(f.pool),
		networkscope.NewFactory(f.pool, nil),
		stopService,
		f.metricsStore,
		clock,
	)
}

func (f *restartFixture) runPass(t *testing.T, clock serverRestartClock) {
	t.Helper()
	_, err := f.newScheduledRestarts(clock).RunIfDue(t.Context())
	require.NoError(t, err)
}

func (f *restartFixture) insertServer(t *testing.T, networkID string, state string, createdAgo time.Duration) string {
	t.Helper()
	f.nextServer++
	var serverID string
	err := f.pool.QueryRow(t.Context(), `
INSERT INTO servers (mc_network_id, server_group_id, serverhost_id, numerical_id, min_memory, max_memory, max_players, state, created_at)
SELECT $1, server_groups.id, serverhosts.id, $2, 512, 1024, 20, $3, now() - $4::interval
FROM server_groups, serverhosts
WHERE server_groups.mc_network_id = $1 AND serverhosts.mc_network_id = $1
RETURNING id`, networkID, f.nextServer, state, createdAgo).Scan(&serverID)
	require.NoError(t, err)
	return serverID
}

func (f *restartFixture) createRequest(t *testing.T, excludedNetworkIDs ...string) string {
	t.Helper()
	return f.createRequestWithCutoff(t, 0, excludedNetworkIDs...)
}

func (f *restartFixture) createRequestWithCutoff(t *testing.T, cutoffAgo time.Duration, excludedNetworkIDs ...string) string {
	t.Helper()
	var requestID string
	err := f.pool.QueryRow(t.Context(), `
INSERT INTO server_restart_requests (name, cutoff, excluded_network_ids)
VALUES ('nightly', now() - $1::interval, $2::uuid[]) RETURNING id`,
		cutoffAgo, append([]string{}, excludedNetworkIDs...),
	).Scan(&requestID)
	require.NoError(t, err)
	return requestID
}

// setRequestWindow takes "HH:MM" bounds, or nil for both to stop around the clock.
func (f *restartFixture) setRequestWindow(t *testing.T, requestID string, start, end any) {
	t.Helper()
	f.exec(t, `UPDATE server_restart_requests SET window_start = $2::time, window_end = $3::time WHERE id = $1`,
		requestID, start, end)
}

func (f *restartFixture) reportNoPlayers(t *testing.T, serverID string, receivedAt time.Time) {
	t.Helper()
	f.reportPlayers(t, serverID, 0, receivedAt)
}

func (f *restartFixture) reportPlayers(t *testing.T, serverID string, playerCount int64, receivedAt time.Time) {
	t.Helper()
	err := f.metricsStore.SetServerMetrics(t.Context(), serverID, cache.ServerMetrics{
		PlayerCount:           playerCount,
		PlayerCountReceivedAt: receivedAt,
	})
	require.NoError(t, err)
}

func (f *restartFixture) readServerState(t *testing.T, serverID string) string {
	t.Helper()
	var state string
	row := f.pool.QueryRow(t.Context(), `SELECT state FROM servers WHERE id = $1`, serverID)
	require.NoError(t, row.Scan(&state))
	return state
}

func (f *restartFixture) isRequestComplete(t *testing.T, requestID string) bool {
	t.Helper()
	var completed bool
	err := f.pool.QueryRow(t.Context(),
		`SELECT completed_at IS NOT NULL FROM server_restart_requests WHERE id = $1`, requestID,
	).Scan(&completed)
	require.NoError(t, err)
	return completed
}

func (f *restartFixture) exec(t *testing.T, sql string, arguments ...any) {
	t.Helper()
	_, err := f.pool.Exec(t.Context(), sql, arguments...)
	require.NoError(t, err)
}

// sequenceClock reports its times in order, then keeps reporting the last.
type sequenceClock struct {
	times []time.Time
}

func (c *sequenceClock) Now() time.Time {
	now := c.times[0]
	if len(c.times) > 1 {
		c.times = c.times[1:]
	}
	return now
}
