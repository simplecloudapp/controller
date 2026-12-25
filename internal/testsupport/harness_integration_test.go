//go:build integration

package testsupport

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/nats-io/nats.go"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"
)

var testEnvironment *Environment

func TestMain(m *testing.M) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)

	environment, err := Start(ctx)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	testEnvironment = environment

	code := m.Run()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 30*time.Second)
	if err := environment.Close(closeCtx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	closeCancel()
	os.Exit(code)
}

func TestTransactionRollsBack(t *testing.T) {
	ctx := t.Context()
	err := testEnvironment.Transaction(ctx, func(database DBTX) error {
		if _, err := database.Exec(ctx, "INSERT INTO controllers (id) VALUES ('rolled-back')"); err != nil {
			return err
		}
		var count int
		if err := database.QueryRow(
			ctx,
			"SELECT COUNT(*) FROM controllers WHERE id = 'rolled-back'",
		).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			t.Errorf("row count inside transaction = %d; want 1", count)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var count int
	if err := testEnvironment.DB().QueryRow(
		ctx,
		"SELECT COUNT(*) FROM controllers WHERE id = 'rolled-back'",
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("row count after rollback = %d; want 0", count)
	}
}

func TestCloneDatabaseUsesMigratedTemplate(t *testing.T) {
	database, cleanup, err := testEnvironment.CloneDatabase(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cleanup(); err != nil {
			t.Errorf("clean up clone: %v", err)
		}
	})

	firstConnection, err := database.pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer firstConnection.Release()
	secondConnection, err := database.pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer secondConnection.Release()

	if _, err := firstConnection.Exec(
		t.Context(),
		"INSERT INTO controllers (id) VALUES ('clone-only')",
	); err != nil {
		t.Fatal(err)
	}

	var cloneCount int
	if err := secondConnection.QueryRow(
		t.Context(),
		"SELECT COUNT(*) FROM controllers WHERE id = 'clone-only'",
	).Scan(&cloneCount); err != nil {
		t.Fatal(err)
	}
	var defaultCount int
	if err := testEnvironment.DB().QueryRow(
		t.Context(),
		"SELECT COUNT(*) FROM controllers WHERE id = 'clone-only'",
	).Scan(&defaultCount); err != nil {
		t.Fatal(err)
	}
	if cloneCount != 1 || defaultCount != 0 {
		t.Errorf(
			"clone/default row counts = %d/%d; want 1/0",
			cloneCount,
			defaultCount,
		)
	}
	if database.URL() == "" {
		t.Error("cloned database URL is empty; independently booted processes need it")
	}
}

func TestFakeServerhostIsReadyAndRecordsScriptedCommands(t *testing.T) {
	identity := ServerhostIdentity{
		NetworkID:    "fake-ready-network",
		ServerhostID: "fake-ready-host",
		ServerID:     "fake-ready-server",
	}
	fake := StartFakeServerhost(t, testEnvironment.NATS(), identity)
	fake.Script(
		ServerhostCommandManualWorkflow,
		ServerhostReject("operator rejected"),
	)

	request := &pb.ExecuteManualWorkflowRequest{
		ServerId:   identity.ServerID,
		WorkflowId: "manual.cleanup",
		Scope:      pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_SERVER,
		StartServerRequest: &pb.StartServerRequest{
			McNetworkId: identity.NetworkID,
			ServerId:    identity.ServerID,
		},
	}
	data, err := proto.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := testEnvironment.NATS().RequestWithContext(
		t.Context(),
		fake.serverhostSubject("workflow.manual"),
		data,
	)
	if err != nil {
		t.Fatalf("immediate request after fake startup: %v", err)
	}
	var ack pb.ExecuteManualWorkflowAcknowledgment
	if err := proto.Unmarshal(msg.Data, &ack); err != nil {
		t.Fatal(err)
	}
	if ack.Accepted || ack.ErrorMessage != "operator rejected" {
		t.Fatalf("workflow acknowledgment = %+v; want explicit rejection", &ack)
	}

	commands, err := fake.WaitFor(t.Context(), ServerhostCommandManualWorkflow, 1)
	if err != nil {
		t.Fatal(err)
	}
	command := commands[0]
	if command.Sequence != 1 {
		t.Errorf("first sequence = %d; want 1", command.Sequence)
	}
	if command.Subject != fake.serverhostSubject("workflow.manual") {
		t.Errorf("subject = %q; want %q", command.Subject, fake.serverhostSubject("workflow.manual"))
	}
	if command.Reply == "" {
		t.Error("reply metadata is empty; want request inbox")
	}
	if command.DecodeError != nil {
		t.Errorf("decode workflow request: %v", command.DecodeError)
	}
	if !proto.Equal(command.ManualWorkflow, request) {
		t.Errorf("decoded request = %v; want %v", command.ManualWorkflow, request)
	}
}

func TestFakeServerhostGatedResponse(t *testing.T) {
	identity := ServerhostIdentity{
		NetworkID:    "fake-concurrent-network",
		ServerhostID: "fake-concurrent-host",
		ServerID:     "fake-concurrent-server",
	}
	fake := StartFakeServerhost(t, testEnvironment.NATS(), identity)
	gate := make(chan struct{})
	fake.Script(
		ServerhostCommandStart,
		ServerhostAfter(gate, ServerhostSuccess()),
	)

	firstRequest := &pb.StartServerRequest{
		McNetworkId: identity.NetworkID,
		ServerId:    identity.ServerID,
		NumericalId: 1,
	}
	firstData, err := proto.Marshal(firstRequest)
	if err != nil {
		t.Fatal(err)
	}
	group := new(errgroup.Group)
	group.Go(func() error {
		_, requestErr := testEnvironment.NATS().RequestWithContext(
			t.Context(),
			fake.serverhostSubject("start"),
			firstData,
		)
		return requestErr
	})
	if _, err := fake.WaitFor(t.Context(), ServerhostCommandStart, 1); err != nil {
		t.Fatal(err)
	}
	close(gate)
	if err := group.Wait(); err != nil {
		t.Fatalf("release gated reply: %v", err)
	}
}

func TestFakeServerhostConcurrentReceipt(t *testing.T) {
	identity := ServerhostIdentity{
		NetworkID:    "fake-concurrent-network",
		ServerhostID: "fake-concurrent-host",
		ServerID:     "fake-concurrent-server",
	}
	fake := StartFakeServerhost(t, testEnvironment.NATS(), identity)
	const concurrentRequests = 8
	concurrent := new(errgroup.Group)
	for i := range concurrentRequests {
		request := &pb.StartServerRequest{
			McNetworkId: identity.NetworkID,
			ServerId:    fmt.Sprintf("%s-%d", identity.ServerID, i),
			NumericalId: int32(i + 2),
		}
		data, marshalErr := proto.Marshal(request)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		concurrent.Go(func() error {
			_, requestErr := testEnvironment.NATS().RequestWithContext(
				t.Context(),
				fake.serverhostSubject("start"),
				data,
			)
			return requestErr
		})
	}
	if err := concurrent.Wait(); err != nil {
		t.Fatalf("concurrent requests: %v", err)
	}

	commands, err := fake.WaitFor(
		t.Context(),
		ServerhostCommandStart,
		concurrentRequests,
	)
	if err != nil {
		t.Fatal(err)
	}
	for i, command := range commands {
		wantSequence := uint64(i + 1)
		if command.Sequence != wantSequence {
			t.Errorf("command %d sequence = %d; want %d", i, command.Sequence, wantSequence)
		}
		if command.DecodeError != nil {
			t.Errorf("command %d decode error: %v", i, command.DecodeError)
		}
	}
}

func TestFakeServerhostCloseUnsubscribesAndCancelsBehavior(t *testing.T) {
	identity := ServerhostIdentity{
		NetworkID:    "fake-close-network",
		ServerhostID: "fake-close-host",
		ServerID:     "fake-close-server",
	}
	fake := StartFakeServerhost(t, testEnvironment.NATS(), identity)
	fake.Script(
		ServerhostCommandStop,
		ServerhostAfter(make(chan struct{}), ServerhostSuccess()),
	)

	requestCtx, cancel := context.WithCancel(t.Context())
	requestDone := make(chan error, 1)
	group := new(errgroup.Group)
	group.Go(func() error {
		_, requestErr := testEnvironment.NATS().RequestWithContext(
			requestCtx,
			fake.serverSubject("stop"),
			nil,
		)
		requestDone <- requestErr
		return nil
	})
	if _, err := fake.WaitFor(t.Context(), ServerhostCommandStop, 1); err != nil {
		t.Fatal(err)
	}
	if err := fake.Close(); err != nil {
		t.Fatal(err)
	}
	cancel()

	select {
	case err := <-requestDone:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("blocked request error = %v; want context cancellation", err)
		}
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	if err := group.Wait(); err != nil {
		t.Fatal(err)
	}

	_, err := testEnvironment.NATS().Request(
		fake.serverSubject("stop"),
		nil,
		100*time.Millisecond,
	)
	if !errors.Is(err, nats.ErrNoResponders) {
		t.Fatalf("request after fake close error = %v; want %v", err, nats.ErrNoResponders)
	}
}

func TestFakeServerhostPublishesDefinedOriginMessages(t *testing.T) {
	identity := ServerhostIdentity{
		NetworkID:    "fake-origin-network",
		ServerhostID: "fake-origin-host",
		ServerID:     "fake-origin-server",
	}
	fake := StartFakeServerhost(t, testEnvironment.NATS(), identity)
	startingSubscription := subscribeSync(t, fake.serverSubject("starting"))
	stoppedSubscription := subscribeSync(t, fake.serverSubject("stopped"))
	cleanupSubscription := subscribeSync(t, fake.serverSubject("cleanup-complete"))
	statusSubscription, err := testEnvironment.NATS().Subscribe(
		fake.serverSubject("status"),
		func(msg *nats.Msg) {
			data, marshalErr := proto.Marshal(&pb.StatusAcknowledgment{
				ServerId: identity.ServerID,
				Accepted: true,
			})
			if marshalErr == nil {
				_ = msg.Respond(data)
			}
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := statusSubscription.Unsubscribe(); err != nil {
			t.Errorf("unsubscribe status responder: %v", err)
		}
	})
	if err := testEnvironment.NATS().Flush(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	assertFakeLifecycleEvents(t, ctx, fake, identity, startingSubscription, stoppedSubscription)
	assertFakeCleanupComplete(t, ctx, fake, identity, cleanupSubscription)
	assertFakeStatus(t, ctx, fake, identity)
}

func assertFakeLifecycleEvents(
	t *testing.T,
	ctx context.Context,
	fake *FakeServerhost,
	identity ServerhostIdentity,
	startingSubscription *nats.Subscription,
	stoppedSubscription *nats.Subscription,
) {
	t.Helper()
	starting := &pb.InternalServerStartingEvent{
		ServerId: identity.ServerID,
		Ip:       "127.0.0.1",
		Port:     25565,
	}
	if err := fake.PublishStarting(ctx, starting); err != nil {
		t.Fatal(err)
	}
	startingMessage, err := startingSubscription.NextMsgWithContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var decodedStarting pb.InternalServerStartingEvent
	if err := proto.Unmarshal(startingMessage.Data, &decodedStarting); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(&decodedStarting, starting) {
		t.Errorf("starting event = %v; want %v", &decodedStarting, starting)
	}

	stopped := &pb.InternalServerStoppedEvent{
		ServerId: identity.ServerID,
		ExitCode: 2,
		Crashed:  true,
		Reason:   "integration",
	}
	if err := fake.PublishStopped(ctx, stopped); err != nil {
		t.Fatal(err)
	}
	stoppedMessage, err := stoppedSubscription.NextMsgWithContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var decodedStopped pb.InternalServerStoppedEvent
	if err := proto.Unmarshal(stoppedMessage.Data, &decodedStopped); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(&decodedStopped, stopped) {
		t.Errorf("stopped event = %v; want %v", &decodedStopped, stopped)
	}
}

func assertFakeStatus(
	t *testing.T,
	ctx context.Context,
	fake *FakeServerhost,
	identity ServerhostIdentity,
) {
	t.Helper()
	status := &pb.ServerStatusEvent{ServerId: identity.ServerID}
	ack, err := fake.SendStatus(ctx, status)
	if err != nil {
		t.Fatal(err)
	}
	if !ack.Accepted || ack.ServerId != identity.ServerID {
		t.Errorf("status acknowledgment = %v; want accepted for %s", ack, identity.ServerID)
	}
}

func assertFakeCleanupComplete(
	t *testing.T,
	ctx context.Context,
	fake *FakeServerhost,
	identity ServerhostIdentity,
	subscription *nats.Subscription,
) {
	t.Helper()
	cleanup := &pb.InternalServerCleanupCompleteEvent{
		ServerId:  identity.ServerID,
		Timestamp: 42,
	}
	if err := fake.PublishCleanupComplete(ctx, cleanup); err != nil {
		t.Fatal(err)
	}
	message, err := subscription.NextMsgWithContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var decoded pb.InternalServerCleanupCompleteEvent
	if err := proto.Unmarshal(message.Data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(&decoded, cleanup) {
		t.Errorf("cleanup complete event = %v; want %v", &decoded, cleanup)
	}
}

func subscribeSync(t *testing.T, subject string) *nats.Subscription {
	t.Helper()
	subscription, err := testEnvironment.NATS().SubscribeSync(subject)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := subscription.Unsubscribe(); err != nil {
			t.Errorf("unsubscribe %s: %v", subject, err)
		}
	})
	return subscription
}
