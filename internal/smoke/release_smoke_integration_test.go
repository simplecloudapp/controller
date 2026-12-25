//go:build integration && smoke

package smoke

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"controller-v2/internal/network/util"
	"controller-v2/internal/testsupport"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
)

func TestReleaseSmoke(t *testing.T) {
	t.Run("startup readiness and clean shutdown", smokeStartup)
	t.Run(
		"HTTP desired state drives an ephemeral server through cleanup and deletion",
		smokeControlPath,
	)
	t.Run("one leader acts and a follower takes over", smokeLeadershipFailover)
	t.Run(
		"a server stopped event during HTTP shutdown still reaches cleanup",
		smokeStoppedEventDuringHTTPShutdown,
	)
}

func smokeStartup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), scenarioTimeout)
	defer cancel()
	database := cloneDatabase(t)
	process := startController(t, database, "smoke-startup")

	health, err := waitForReady(ctx, process)
	if err != nil {
		t.Fatalf("wait for explicit controller readiness: %v\nlogs:\n%s", err, process.output.String())
	}
	assertHealthyDependencies(t, health)
	var live map[string]string
	if err := requestJSON(
		ctx, http.MethodGet, process.baseURL+"/livez", nil, nil, http.StatusOK, &live,
	); err != nil {
		t.Fatal(err)
	}
	if live["status"] != "pass" {
		t.Errorf("live status = %q; want pass", live["status"])
	}
	if err := process.Stop(ctx); err != nil {
		t.Fatalf("graceful controller shutdown: %v\nlogs:\n%s", err, process.output.String())
	}
	if process.logCount("Application started", `"controller_id":"smoke-startup"`) != 1 {
		t.Errorf("startup log count != 1\nlogs:\n%s", process.output.String())
	}
}

func smokeControlPath(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), scenarioTimeout)
	defer cancel()
	database := cloneDatabase(t)
	process, server := startAvailableServer(t, ctx, database, "smoke-control")
	stopGate := make(chan struct{})
	server.fake.Script(
		testsupport.ServerhostCommandStop,
		testsupport.ServerhostAfter(stopGate, testsupport.ServerhostSuccess()),
	)
	deactivateServerGroup(t, ctx, process, server.credential, server.groupID)
	stops, err := server.fake.WaitFor(ctx, testsupport.ServerhostCommandStop, 1)
	if err != nil {
		t.Fatal(err)
	}
	assertExactStopRequest(t, stops[0], server.credential.networkID, server.serverID)
	if err := server.fake.PublishStopped(ctx, &pb.InternalServerStoppedEvent{
		ServerId: server.serverID,
		ExitCode: 0,
		Reason:   "desired state inactive",
	}); err != nil {
		t.Fatal(err)
	}
	if err := waitForServerState(ctx, database.DB(), server.serverID, util.ServerStateCleanup); err != nil {
		t.Fatal(err)
	}
	close(stopGate)
	assertNoDuplicateCommands(t, ctx, process, server.fake)
	if err := server.fake.PublishCleanupComplete(
		ctx,
		&pb.InternalServerCleanupCompleteEvent{ServerId: server.serverID},
	); err != nil {
		t.Fatal(err)
	}
	if err := waitForEphemeralServerDeletionAfterCleanup(
		ctx,
		database.DB(),
		server.serverID,
	); err != nil {
		t.Fatal(err)
	}
}

func smokeStoppedEventDuringHTTPShutdown(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), scenarioTimeout)
	defer cancel()
	database := cloneDatabase(t)
	process, server := startAvailableServer(t, ctx, database, "smoke-stopped-during-shutdown")
	heldRequest := holdHTTPRequest(t, ctx, process)
	stopped := make(chan error, 1)
	go func() { stopped <- process.Stop(ctx) }()

	err := await(ctx, "wait for controller to leave the cluster", func() (bool, error) {
		var left bool
		const query = "SELECT NOT EXISTS (SELECT 1 FROM controllers WHERE id = $1)"
		err := database.DB().QueryRow(ctx, query, process.id).Scan(&left)
		return left, err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.fake.PublishStopped(ctx, &pb.InternalServerStoppedEvent{
		ServerId: server.serverID,
		Reason:   "stopped during controller shutdown",
	}); err != nil {
		t.Fatal(err)
	}
	if err := waitForServerState(ctx, database.DB(), server.serverID, util.ServerStateCleanup); err != nil {
		t.Fatalf("%v\nlogs:\n%s", err, process.output.String())
	}
	select {
	case err := <-stopped:
		t.Fatalf("controller exited before the held HTTP request finished: %v", err)
	default:
	}
	_ = heldRequest.Close()
	if err := <-stopped; err != nil {
		t.Fatalf("graceful controller shutdown: %v\nlogs:\n%s", err, process.output.String())
	}
}

func holdHTTPRequest(t testing.TB, ctx context.Context, process *controllerProcess) net.Conn {
	t.Helper()
	address := strings.TrimPrefix(process.baseURL, "http://")
	connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	if deadline, ok := ctx.Deadline(); ok {
		if err := connection.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
	}

	// A 100 Continue confirms that the handler is waiting for the body before we send SIGTERM.
	const headers = "POST /v0/networks/verify HTTP/1.1\r\n" +
		"Host: controller\r\n" +
		"Expect: 100-continue\r\n" +
		"Content-Length: 2\r\n\r\n"
	if _, err := io.WriteString(connection, headers); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(connection), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusContinue {
		t.Fatalf("held request returned %s, want 100 Continue", response.Status)
	}
	return connection
}

type availableServer struct {
	credential networkCredential
	groupID    string
	serverID   string
	fake       *testsupport.FakeServerhost
}

func startAvailableServer(
	t *testing.T,
	ctx context.Context,
	database *testsupport.Database,
	controllerID string,
) (*controllerProcess, availableServer) {
	t.Helper()
	bootstrap, err := seedBootstrapCredential(ctx, database.DB())
	if err != nil {
		t.Fatal(err)
	}
	process := startController(t, database, controllerID)
	if _, err := waitForReady(ctx, process); err != nil {
		t.Fatalf("wait for controller readiness: %v\nlogs:\n%s", err, process.output.String())
	}

	credential := registerNetwork(t, ctx, process, bootstrap)
	verifyNetwork(t, ctx, process, credential)
	serverhostID := registerServerhost(t, ctx, process, credential)
	startFake := testsupport.StartFakeServerhost(t, suite.environment.NATS(), testsupport.ServerhostIdentity{
		NetworkID:    credential.networkID,
		ServerhostID: serverhostID,
		ServerID:     "awaiting-start-request",
	})
	group := createActiveServerGroup(t, ctx, process, credential)

	starts, err := startFake.WaitFor(ctx, testsupport.ServerhostCommandStart, 1)
	if err != nil {
		t.Fatal(err)
	}
	serverID := assertExactStartRequest(t, starts[0], credential.networkID, serverhostID)
	if len(startFake.Received(testsupport.ServerhostCommandStart)) != 1 {
		t.Fatal("fake serverhost received duplicate start commands")
	}
	if err := startFake.Close(); err != nil {
		t.Fatalf("rebind fake to allocated server ID: %v", err)
	}

	runtimeFake := testsupport.StartFakeServerhost(t, suite.environment.NATS(), testsupport.ServerhostIdentity{
		NetworkID:    credential.networkID,
		ServerhostID: serverhostID,
		ServerID:     serverID,
	})
	driveObservedLifecycle(t, ctx, database.DB(), runtimeFake, serverID)
	return process, availableServer{
		credential: credential,
		groupID:    group.ServerGroupID,
		serverID:   serverID,
		fake:       runtimeFake,
	}
}

func smokeLeadershipFailover(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), scenarioTimeout)
	defer cancel()
	database := cloneDatabase(t)
	first := startController(t, database, "smoke-leader-a")
	second := startController(t, database, "smoke-leader-b")
	for _, process := range []*controllerProcess{first, second} {
		if _, err := waitForReady(ctx, process); err != nil {
			t.Fatalf("wait for %s readiness: %v\nlogs:\n%s", process.id, err, process.output.String())
		}
	}

	leaderID, transitions := waitForLeader(t, ctx, database.DB(), first.id, second.id)
	if transitions != 1 {
		t.Fatalf("initial leader transitions = %d; want 1", transitions)
	}
	leader, follower := identifyLeaderProcesses(t, leaderID, first, second)
	firstNetwork, _, err := seedLeaderAssignmentPrerequisites(
		ctx,
		database.DB(),
		"smoke-first-action",
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := waitForAssignedController(ctx, database.DB(), firstNetwork); err != nil {
		t.Fatal(err)
	}
	assertOnlyProcessAssigned(t, ctx, leader, follower, firstNetwork)

	if err := leader.Stop(ctx); err != nil {
		t.Fatalf("stop elected leader %s: %v", leader.id, err)
	}
	if _, err := database.DB().Exec(
		ctx,
		"UPDATE leader_election SET lease_expires = NOW() - INTERVAL '1 second' WHERE id = 1",
	); err != nil {
		t.Fatalf("expire stopped leader lease: %v", err)
	}
	secondNetwork, _, err := seedLeaderAssignmentPrerequisites(
		ctx,
		database.DB(),
		"smoke-failover-action",
	)
	if err != nil {
		t.Fatal(err)
	}
	waitForSpecificLeader(t, ctx, database.DB(), follower.id, 2)
	if _, err := waitForAssignedController(ctx, database.DB(), secondNetwork); err != nil {
		t.Fatal(err)
	}
	assertOnlyProcessAssigned(t, ctx, follower, leader, secondNetwork)
	waitForFurtherLeaderWork(t, ctx, follower, 2)
	assertOnlyProcessAssigned(t, ctx, follower, leader, secondNetwork)
}

type readinessStatus struct {
	Status string                    `json:"status"`
	Checks map[string]readinessCheck `json:"checks"`
}

type readinessCheck struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

func waitForReady(
	ctx context.Context,
	process *controllerProcess,
) (readinessStatus, error) {
	var status readinessStatus
	var lastErr error
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-process.waitDone:
			return status, fmt.Errorf(
				"controller exited before readiness: %v",
				process.exitError(),
			)
		default:
		}
		status = readinessStatus{}
		lastErr = requestJSON(
			ctx,
			http.MethodGet,
			process.baseURL+"/readyz",
			nil,
			nil,
			http.StatusOK,
			&status,
		)
		if lastErr == nil && status.Status == "pass" {
			return status, nil
		}
		select {
		case <-ctx.Done():
			return status, fmt.Errorf(
				"wait for /readyz: last error: %v: %w",
				lastErr,
				ctx.Err(),
			)
		case <-process.waitDone:
			return status, fmt.Errorf(
				"controller exited before readiness: %v",
				process.exitError(),
			)
		case <-ticker.C:
		}
	}
}

func assertHealthyDependencies(t testing.TB, health readinessStatus) {
	t.Helper()
	if health.Status != "pass" {
		t.Errorf("readiness status = %q; want pass", health.Status)
	}
	for _, name := range []string{"postgres", "nats"} {
		check, ok := health.Checks[name]
		if !ok || check.Status != "pass" {
			t.Errorf("%s readiness = %+v, present=%v; want pass", name, check, ok)
		}
	}
}
