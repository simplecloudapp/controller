//go:build integration

package communicator

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/networkstate"
	"controller-v2/internal/server"
	"controller-v2/internal/testsupport"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/google/uuid"
	natsgo "github.com/nats-io/nats.go"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"
)

func TestManualWorkflowDispatcher_OwnTimeoutIsNATSTimeout(t *testing.T) {
	const subject = "11111111-1111-4111-8111-111111111111.serverhost.host-workflow-timeout.workflow.manual"

	subscription, err := integrationEnvironment.NATS().Subscribe(subject, func(*natsgo.Msg) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := subscription.Unsubscribe(); err != nil {
			t.Errorf("unsubscribe no-reply serverhost: %v", err)
		}
	})
	if err := integrationEnvironment.NATS().Flush(); err != nil {
		t.Fatal(err)
	}

	dispatcher := NewManualWorkflowDispatcher(
		integrationManager,
		NewInFlightTracker(1),
	)
	dispatcher.requestTimeout = 50 * time.Millisecond

	_, err = dispatcher.sendNatsWorkflowRequest(t.Context(), subject, []byte("workflow"))
	if !errors.Is(err, natsgo.ErrTimeout) {
		t.Fatalf("dispatcher-owned deadline error = %v; want %v", err, natsgo.ErrTimeout)
	}
}

func TestManualWorkflowDispatcher_ParentDeadlineRemainsContextError(t *testing.T) {
	const subject = "22222222-2222-4222-8222-222222222222.serverhost.host-workflow-parent.workflow.manual"

	subscription, err := integrationEnvironment.NATS().Subscribe(subject, func(*natsgo.Msg) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := subscription.Unsubscribe(); err != nil {
			t.Errorf("unsubscribe no-reply serverhost: %v", err)
		}
	})
	if err := integrationEnvironment.NATS().Flush(); err != nil {
		t.Fatal(err)
	}

	dispatcher := NewManualWorkflowDispatcher(
		integrationManager,
		NewInFlightTracker(1),
	)
	dispatcher.requestTimeout = time.Second
	parentCtx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	_, err = dispatcher.sendNatsWorkflowRequest(parentCtx, subject, []byte("workflow"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("parent deadline error = %v; want %v", err, context.DeadlineExceeded)
	}
	if errors.Is(err, natsgo.ErrTimeout) {
		t.Fatalf("parent deadline error = %v; must not be treated as NATS timeout", err)
	}
}

func TestNatsServerHostCommunicator_StartUsesProtocolAndUpdatesState(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	err := integrationEnvironment.Transaction(ctx, func(database testsupport.DBTX) error {
		fixture := newStartIntegrationFixture()
		if err := fixture.seed(ctx, database); err != nil {
			return err
		}
		scope, err := networkscope.NewFactory(database, nil).ForNetwork(fixture.networkID.String())
		if err != nil {
			return err
		}

		fake := testsupport.StartFakeServerhost(t, integrationEnvironment.NATS(), fixture.identity())
		otherNetwork := testsupport.StartFakeServerhost(t, integrationEnvironment.NATS(), testsupport.ServerhostIdentity{
			NetworkID:    uuid.NewString(),
			ServerhostID: uuid.NewString(),
			ServerID:     uuid.NewString(),
		})
		otherHost := testsupport.StartFakeServerhost(t, integrationEnvironment.NATS(), testsupport.ServerhostIdentity{
			NetworkID:    fixture.networkID.String(),
			ServerhostID: uuid.NewString(),
			ServerID:     uuid.NewString(),
		})
		eventSubject := fmt.Sprintf("%s.event.server.started", fixture.networkID)
		eventSubscription, err := integrationEnvironment.NATS().SubscribeSync(eventSubject)
		if err != nil {
			return err
		}
		t.Cleanup(func() {
			if err := eventSubscription.Unsubscribe(); err != nil {
				t.Errorf("unsubscribe started event: %v", err)
			}
		})
		if err := integrationEnvironment.NATS().Flush(); err != nil {
			return err
		}

		tracker := NewInFlightTracker(1)
		communicator := NewNatsServerHostCommunicator(
			integrationManager,
			events.NewEventPublisher(integrationManager, nil, networkstate.NewPrimaryCommitReporter(database, integrationManager)),
			tracker,
			NewStopRequestDispatcher(integrationManager, tracker),
		)
		request := fixture.startRequest()
		communicator.CommunicateChanges(
			ctx,
			scope,
			nil,
			[]server.StartRequestAndHost{{
				Request: request,
				Host:    &db.Serverhost{ID: uuidToPG(fixture.serverhostID)},
			}},
		)

		commands, err := fake.WaitFor(ctx, testsupport.ServerhostCommandStart, 1)
		if err != nil {
			return err
		}
		assertStartCommand(t, commands[0], fixture, request)
		if err := assertStartEffects(ctx, t, database, eventSubscription, fixture); err != nil {
			return err
		}
		assertFakeIsolation(t, otherNetwork, otherHost)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertStartCommand(
	t *testing.T,
	command testsupport.ServerhostCommand,
	fixture startIntegrationFixture,
	request *pb.StartServerRequest,
) {
	t.Helper()
	wantSubject := fmt.Sprintf("%s.serverhost.%s.start", fixture.networkID, fixture.serverhostID)
	if command.Subject != wantSubject {
		t.Errorf("start subject = %q; want %q", command.Subject, wantSubject)
	}
	if command.DecodeError != nil {
		t.Errorf("decode start request: %v", command.DecodeError)
	}
	if !proto.Equal(command.Start, request) {
		t.Errorf("decoded start request = %v; want %v", command.Start, request)
	}
}

func assertStartEffects(
	ctx context.Context,
	t *testing.T,
	database testsupport.DBTX,
	eventSubscription *natsgo.Subscription,
	fixture startIntegrationFixture,
) error {
	t.Helper()
	eventMessage, err := eventSubscription.NextMsgWithContext(ctx)
	if err != nil {
		return fmt.Errorf("wait for server started event: %w", err)
	}
	var started pb.ServerStartedEvent
	if err := proto.Unmarshal(eventMessage.Data, &started); err != nil {
		return err
	}
	if started.ServerId != fixture.serverID.String() ||
		started.NetworkId != fixture.networkID.String() {
		t.Errorf("started event IDs = %s/%s; want %s/%s",
			started.NetworkId, started.ServerId, fixture.networkID, fixture.serverID)
	}
	var state string
	if err := database.QueryRow(ctx, "SELECT state FROM servers WHERE id = $1", fixture.serverID).Scan(&state); err != nil {
		return err
	}
	if state != util.ServerStatePreparing {
		t.Errorf("server state = %q; want %q", state, util.ServerStatePreparing)
	}
	return nil
}

func assertFakeIsolation(
	t *testing.T,
	otherNetwork *testsupport.FakeServerhost,
	otherHost *testsupport.FakeServerhost,
) {
	t.Helper()
	if received := otherNetwork.ReceivedAll(); len(received) != 0 {
		t.Errorf("other-network fake received %d command(s); want none", len(received))
	}
	if received := otherHost.ReceivedAll(); len(received) != 0 {
		t.Errorf("other-host/server fake received %d command(s); want none", len(received))
	}
}

func TestManualWorkflowDispatcher_RealNATSBehaviorMatrix(t *testing.T) {
	tests := []workflowBehaviorCase{
		{
			name: "success",
			behavior: func(context.Context, testsupport.ServerhostCommand) testsupport.ServerhostReply {
				return testsupport.ServerhostReply{
					Mode:       testsupport.ServerhostReplySuccess,
					DurationMS: 37,
				}
			},
			wantAccepted:   true,
			wantSuccess:    true,
			wantDurationMS: 37,
		},
		{
			name:             "rejection",
			behavior:         testsupport.ServerhostReject("workflow disabled"),
			wantErrorMessage: "workflow disabled",
		},
		{
			name:             "execution failure",
			behavior:         testsupport.ServerhostExecutionFailure("setup failed", 19),
			wantAccepted:     true,
			wantDurationMS:   19,
			wantErrorMessage: "setup failed",
		},
		{
			name:             "malformed reply",
			behavior:         testsupport.ServerhostMalformedReply(),
			wantErrorMessage: "failed to decode workflow acknowledgment",
		},
		{
			name:             "dispatcher timeout",
			behavior:         testsupport.ServerhostNoReply(),
			requestTimeout:   50 * time.Millisecond,
			wantErrorMessage: "serverhost did not acknowledge workflow request in time",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runWorkflowBehaviorCase(t, tt)
		})
	}
}

type workflowBehaviorCase struct {
	name             string
	behavior         testsupport.ServerhostBehavior
	requestTimeout   time.Duration
	wantAccepted     bool
	wantSuccess      bool
	wantDurationMS   int64
	wantErrorMessage string
}

func runWorkflowBehaviorCase(t *testing.T, test workflowBehaviorCase) {
	t.Helper()
	identity := testsupport.ServerhostIdentity{
		NetworkID:    uuid.NewString(),
		ServerhostID: uuid.NewString(),
		ServerID:     uuid.NewString(),
	}
	fake := testsupport.StartFakeServerhost(t, integrationEnvironment.NATS(), identity)
	fake.Script(testsupport.ServerhostCommandManualWorkflow, test.behavior)
	dispatcher := NewManualWorkflowDispatcher(
		integrationManager,
		NewInFlightTracker(1),
	)
	if test.requestTimeout != 0 {
		dispatcher.requestTimeout = test.requestTimeout
	}
	request := manualWorkflowRequest(identity)
	outcomes := dispatcher.DispatchManualWorkflowRequests(
		t.Context(),
		identity.NetworkID,
		[]server.ManualWorkflowDispatchRequest{request},
	)
	if len(outcomes) != 1 {
		t.Fatalf("outcome count = %d; want 1", len(outcomes))
	}
	outcome := outcomes[0]
	if outcome.Accepted != test.wantAccepted ||
		outcome.Success != test.wantSuccess ||
		outcome.DurationMs != test.wantDurationMS ||
		outcome.ErrorMessage != test.wantErrorMessage {
		t.Errorf("outcome = %+v; want accepted=%v success=%v duration=%d error=%q",
			outcome, test.wantAccepted, test.wantSuccess, test.wantDurationMS, test.wantErrorMessage)
	}
	commands, err := fake.WaitFor(t.Context(), testsupport.ServerhostCommandManualWorkflow, 1)
	if err != nil {
		t.Fatal(err)
	}
	assertWorkflowCommand(t, commands[0], identity, request)
}

func assertWorkflowCommand(
	t *testing.T,
	command testsupport.ServerhostCommand,
	identity testsupport.ServerhostIdentity,
	request server.ManualWorkflowDispatchRequest,
) {
	t.Helper()
	wantSubject := fmt.Sprintf(
		"%s.serverhost.%s.workflow.manual",
		identity.NetworkID,
		identity.ServerhostID,
	)
	if command.Subject != wantSubject {
		t.Errorf("workflow subject = %q; want %q", command.Subject, wantSubject)
	}
	if command.DecodeError != nil {
		t.Errorf("decode workflow request: %v", command.DecodeError)
	}
	if command.ManualWorkflow == nil {
		t.Fatal("decoded workflow request = nil; want populated protobuf")
	}
	if command.ManualWorkflow.GetServerId() != request.ServerID {
		t.Errorf("workflow server ID = %q; want %q",
			command.ManualWorkflow.GetServerId(), request.ServerID)
	}
	if command.ManualWorkflow.GetWorkflowId() != request.WorkflowID {
		t.Errorf("workflow ID = %q; want %q",
			command.ManualWorkflow.GetWorkflowId(), request.WorkflowID)
	}
	if command.ManualWorkflow.GetScope() != request.Scope ||
		request.Scope != pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_SERVER_GROUP {
		t.Errorf("workflow scope = %s; want exact non-default scope %s",
			command.ManualWorkflow.GetScope(), request.Scope)
	}
	assertWorkflowStartRequest(t, command.ManualWorkflow.GetStartServerRequest(), request.StartRequest)
}

func TestManualWorkflowDispatcher_ParentCancellationOverRealNATS(t *testing.T) {
	identity := testsupport.ServerhostIdentity{
		NetworkID:    uuid.NewString(),
		ServerhostID: uuid.NewString(),
		ServerID:     uuid.NewString(),
	}
	fake := testsupport.StartFakeServerhost(t, integrationEnvironment.NATS(), identity)
	fake.Script(testsupport.ServerhostCommandManualWorkflow, testsupport.ServerhostNoReply())
	dispatcher := NewManualWorkflowDispatcher(
		integrationManager,
		NewInFlightTracker(1),
	)
	dispatcher.requestTimeout = time.Second
	requestCtx, cancel := context.WithCancel(t.Context())
	outcomes := make(chan []server.ManualWorkflowDispatchOutcome, 1)
	group := new(errgroup.Group)
	group.Go(func() error {
		outcomes <- dispatcher.DispatchManualWorkflowRequests(
			requestCtx,
			identity.NetworkID,
			[]server.ManualWorkflowDispatchRequest{manualWorkflowRequest(identity)},
		)
		return nil
	})
	commands, err := fake.WaitFor(t.Context(), testsupport.ServerhostCommandManualWorkflow, 1)
	if err != nil {
		t.Fatal(err)
	}
	request := manualWorkflowRequest(identity)
	assertWorkflowCommand(t, commands[0], identity, request)
	cancel()
	if err := group.Wait(); err != nil {
		t.Fatal(err)
	}
	outcome := (<-outcomes)[0]
	if outcome.ErrorMessage != "failed to send workflow request to serverhost" {
		t.Errorf("canceled outcome error = %q; want preserved parent cancellation failure", outcome.ErrorMessage)
	}
}
