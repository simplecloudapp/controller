//go:build integration

package communicator

import (
	"context"
	"runtime"
	"testing"
	"time"

	"controller-v2/internal/testsupport"

	"github.com/google/uuid"
)

func TestStopRequestDispatcher_PublicPathUsesExactWireContractAndTreatsOwnTimeoutAsSuccess(
	t *testing.T,
) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	identity := testsupport.ServerhostIdentity{
		NetworkID:    "33333333-3333-4333-8333-333333333333",
		ServerhostID: "stop-contract-host",
		ServerID:     "stop-contract-target",
	}
	target, sameNetwork, otherNetwork := startStopContractFakes(t, identity)
	target.Script(testsupport.ServerhostCommandStop, testsupport.ServerhostNoReply())

	tracker := NewInFlightTracker(1)
	dispatcher := NewStopRequestDispatcher(integrationManager, tracker)
	dispatcher.requestTimeout = 75 * time.Millisecond
	dispatcher.DispatchStopRequests(ctx, identity.NetworkID, []string{identity.ServerID})

	commands, err := target.WaitFor(ctx, testsupport.ServerhostCommandStop, 1)
	if err != nil {
		t.Fatal(err)
	}
	assertExactStopCommand(t, commands[0])

	event, err := waitForStopDispatchLog(ctx, identity.NetworkID, identity.ServerID)
	if err != nil {
		t.Fatal(err)
	}
	if event.Outcome != "success" || !event.Timeout || event.ErrorType != "" {
		t.Errorf(
			"dispatcher-owned timeout event = %+v; want benign success with timeout=true",
			event,
		)
	}
	assertTrackerIdle(t, ctx, tracker, identity.NetworkID)
	assertStopFakeIsolation(t, sameNetwork, otherNetwork)
}

func TestStopRequestDispatcher_PublicPathKeepsParentTerminationAsFailure(t *testing.T) {
	for _, termination := range []string{"cancellation", "deadline"} {
		t.Run(termination, func(t *testing.T) {
			runParentTerminationStopCase(t, termination)
		})
	}
}

func runParentTerminationStopCase(t *testing.T, termination string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	identity := testsupport.ServerhostIdentity{
		NetworkID:    uuid.NewString(),
		ServerhostID: "stop-parent-" + termination + "-host",
		ServerID:     "stop-parent-" + termination + "-server",
	}
	fake := testsupport.StartFakeServerhost(t, integrationEnvironment.NATS(), identity)
	fake.Script(testsupport.ServerhostCommandStop, testsupport.ServerhostNoReply())

	tracker := NewInFlightTracker(1)
	dispatcher := NewStopRequestDispatcher(integrationManager, tracker)
	dispatcher.requestTimeout = time.Second
	parentCtx, parentCancel := parentTerminationContext(ctx, termination)
	defer parentCancel()

	dispatcher.DispatchStopRequests(parentCtx, identity.NetworkID, []string{identity.ServerID})
	if _, err := fake.WaitFor(ctx, testsupport.ServerhostCommandStop, 1); err != nil {
		t.Fatal(err)
	}
	if termination == "cancellation" {
		parentCancel()
	}

	event, err := waitForStopDispatchLog(ctx, identity.NetworkID, identity.ServerID)
	if err != nil {
		t.Fatal(err)
	}
	if event.Outcome != "error" ||
		event.ErrorType != "nats_request_failed" ||
		event.Timeout {
		t.Errorf(
			"parent %s event = %+v; want NATS request failure, not benign timeout",
			termination,
			event,
		)
	}
	assertTrackerIdle(t, ctx, tracker, identity.NetworkID)
}

func parentTerminationContext(
	ctx context.Context,
	termination string,
) (context.Context, context.CancelFunc) {
	if termination == "deadline" {
		return context.WithTimeout(ctx, 100*time.Millisecond)
	}
	return context.WithCancel(ctx)
}

func startStopContractFakes(
	t *testing.T,
	targetIdentity testsupport.ServerhostIdentity,
) (
	*testsupport.FakeServerhost,
	*testsupport.FakeServerhost,
	*testsupport.FakeServerhost,
) {
	t.Helper()
	target := testsupport.StartFakeServerhost(t, integrationEnvironment.NATS(), targetIdentity)
	sameNetwork := testsupport.StartFakeServerhost(t, integrationEnvironment.NATS(), testsupport.ServerhostIdentity{
		NetworkID:    targetIdentity.NetworkID,
		ServerhostID: "stop-contract-other-host",
		ServerID:     "stop-contract-other-server",
	})
	otherNetwork := testsupport.StartFakeServerhost(t, integrationEnvironment.NATS(), testsupport.ServerhostIdentity{
		NetworkID:    "44444444-4444-4444-8444-444444444444",
		ServerhostID: "stop-contract-remote-host",
		ServerID:     targetIdentity.ServerID,
	})
	return target, sameNetwork, otherNetwork
}

func assertExactStopCommand(t *testing.T, command testsupport.ServerhostCommand) {
	t.Helper()
	const wantSubject = "33333333-3333-4333-8333-333333333333.server.stop-contract-target.stop"
	if command.Subject != wantSubject {
		t.Errorf("stop subject = %q; want exact production subject %q", command.Subject, wantSubject)
	}
	if command.Stop == nil || command.Stop.ServerID != "stop-contract-target" {
		t.Errorf("decoded stop command = %+v; want target server identity", command.Stop)
	}
	if len(command.Payload) != 0 || len(command.Stop.Payload) != 0 {
		t.Errorf(
			"stop payload bytes = %x/%x; want zero-byte production payload",
			command.Payload,
			command.Stop.Payload,
		)
	}
}

func assertTrackerIdle(
	t *testing.T,
	ctx context.Context,
	tracker *InFlightTracker,
	networkID string,
) {
	t.Helper()
	for {
		stats := tracker.GetStats()
		if stats.TotalInFlight == 0 {
			if stats.PerNetworkStats[networkID] != 0 {
				t.Errorf("network in-flight count = %d; want 0", stats.PerNetworkStats[networkID])
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("wait for public dispatcher completion: %v; stats=%+v", ctx.Err(), stats)
		default:
			runtime.Gosched()
		}
	}
}

func assertStopFakeIsolation(
	t *testing.T,
	sameNetwork *testsupport.FakeServerhost,
	otherNetwork *testsupport.FakeServerhost,
) {
	t.Helper()
	if commands := sameNetwork.Received(testsupport.ServerhostCommandStop); len(commands) != 0 {
		t.Errorf("same-network different-server fake received %d stop command(s); want none", len(commands))
	}
	if commands := otherNetwork.Received(testsupport.ServerhostCommandStop); len(commands) != 0 {
		t.Errorf("other-network fake received %d stop command(s); want none", len(commands))
	}
}
