package communicator

import (
	"context"
	"controller-v2/internal/server"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	natsgo "github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

type fakeWorkflowNATSRequester struct {
	mu       sync.Mutex
	subjects []string
	payloads [][]byte
	calledCh chan struct{}
	once     sync.Once
}

func newFakeWorkflowNATSRequester() *fakeWorkflowNATSRequester {
	return &fakeWorkflowNATSRequester{
		calledCh: make(chan struct{}),
	}
}

func (f *fakeWorkflowNATSRequester) RequestWithContext(_ context.Context, subject string, data []byte) (*natsgo.Msg, error) {
	f.mu.Lock()
	f.subjects = append(f.subjects, subject)
	f.payloads = append(f.payloads, data)
	f.mu.Unlock()

	f.once.Do(func() {
		close(f.calledCh)
	})

	var request pb.ExecuteManualWorkflowRequest
	if err := proto.Unmarshal(data, &request); err != nil {
		return nil, err
	}

	ackBytes, err := proto.Marshal(&pb.ExecuteManualWorkflowAcknowledgment{
		Accepted:   true,
		Success:    true,
		ServerId:   request.GetServerId(),
		WorkflowId: request.GetWorkflowId(),
		Timestamp:  time.Now().Unix(),
		DurationMs: 135,
	})
	if err != nil {
		return nil, err
	}

	return &natsgo.Msg{Data: ackBytes}, nil
}

func TestManualWorkflowDispatcher_NormalizesAndRequests(t *testing.T) {
	requester := newFakeWorkflowNATSRequester()
	dispatcher := NewManualWorkflowDispatcher(requester, NewInFlightTracker(10))

	outcomes := dispatcher.DispatchManualWorkflowRequests(context.Background(), "network-a", []server.ManualWorkflowDispatchRequest{
		{
			ServerID:     "server-a",
			ServerhostID: "host-a",
			WorkflowID:   "manual.cleanup",
			Scope:        pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_SERVER_GROUP,
			StartRequest: &pb.StartServerRequest{ServerId: "server-a", McNetworkId: "network-a"},
		},
		{
			ServerID:     "server-a",
			ServerhostID: "host-a",
			WorkflowID:   "manual.cleanup",
			Scope:        pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_SERVER_GROUP,
			StartRequest: &pb.StartServerRequest{ServerId: "server-a", McNetworkId: "network-a"},
		},
		{
			ServerID:     "server-b",
			ServerhostID: "host-b",
			WorkflowID:   "manual.cleanup",
			Scope:        pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_SERVER_GROUP,
			StartRequest: &pb.StartServerRequest{ServerId: "server-b", McNetworkId: "network-a"},
		},
		{
			ServerID:     "server-c",
			ServerhostID: "",
			WorkflowID:   "manual.cleanup",
			Scope:        pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_SERVER_GROUP,
			StartRequest: &pb.StartServerRequest{ServerId: "server-c", McNetworkId: "network-a"},
		},
	})

	if len(outcomes) != 2 {
		t.Fatalf("expected 2 outcomes, got %d", len(outcomes))
	}

	for _, outcome := range outcomes {
		if !outcome.Accepted || !outcome.Success {
			t.Fatalf("expected accepted successful outcome, got %+v", outcome)
		}
	}

	select {
	case <-requester.calledCh:
	case <-time.After(1 * time.Second):
		t.Fatal("expected request calls")
	}

	requester.mu.Lock()
	callCount := len(requester.subjects)
	payloadCopy := append([][]byte(nil), requester.payloads...)
	subjectCopy := append([]string(nil), requester.subjects...)
	requester.mu.Unlock()

	if callCount != 2 {
		t.Fatalf("expected exactly 2 request calls, got %d", callCount)
	}

	expectedSubjects := map[string]bool{
		"network-a.serverhost.host-a.workflow.manual": false,
		"network-a.serverhost.host-b.workflow.manual": false,
	}
	for _, subject := range subjectCopy {
		if _, ok := expectedSubjects[subject]; !ok {
			t.Fatalf("unexpected subject: %s", subject)
		}
		expectedSubjects[subject] = true
	}
	for subject, seen := range expectedSubjects {
		if !seen {
			t.Fatalf("expected subject %s to be requested", subject)
		}
	}

	for _, payload := range payloadCopy {
		var workflowRequest pb.ExecuteManualWorkflowRequest
		if err := proto.Unmarshal(payload, &workflowRequest); err != nil {
			t.Fatalf("failed to unmarshal manual workflow request: %v", err)
		}
		if workflowRequest.GetServerId() == "" {
			t.Fatal("expected workflow request server id")
		}
		if workflowRequest.GetWorkflowId() == "" {
			t.Fatal("expected workflow request workflow id")
		}
		if workflowRequest.GetStartServerRequest() == nil {
			t.Fatal("expected nested start server request")
		}
	}
}

// slowWorkflowNATSRequester is a serverhost that acknowledges a workflow only after it finishes running.
type slowWorkflowNATSRequester struct {
	runDuration time.Duration
	acknowledge *fakeWorkflowNATSRequester
}

func (f *slowWorkflowNATSRequester) RequestWithContext(ctx context.Context, subject string, data []byte) (*natsgo.Msg, error) {
	time.Sleep(f.runDuration)
	return f.acknowledge.RequestWithContext(ctx, subject, data)
}

func TestManualWorkflowDispatcher_KeepsServerInFlightUntilAcknowledged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		workflowDuration := 90 * time.Second
		stopArrivesAfter := 75 * time.Second
		tracker := NewInFlightTracker(10)
		workflowRequester := &slowWorkflowNATSRequester{
			runDuration: workflowDuration,
			acknowledge: newFakeWorkflowNATSRequester(),
		}
		workflowDispatcher := NewManualWorkflowDispatcher(workflowRequester, tracker)
		stopRequester := newFakeStopNATSRequester()
		stopDispatcher := NewStopRequestDispatcher(stopRequester, tracker)
		workflowRequest := server.ManualWorkflowDispatchRequest{
			ServerID:     "server-a",
			ServerhostID: "host-a",
			WorkflowID:   "manual.cleanup",
			Scope:        pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_SERVER,
			StartRequest: &pb.StartServerRequest{ServerId: "server-a", McNetworkId: "network-a"},
		}
		workflowRequests := []server.ManualWorkflowDispatchRequest{workflowRequest}

		var workflowRun sync.WaitGroup
		workflowRun.Go(func() {
			workflowDispatcher.DispatchManualWorkflowRequests(context.Background(), "network-a", workflowRequests)
		})
		time.Sleep(stopArrivesAfter)
		stopDispatcher.DispatchStopRequests(context.Background(), "network-a", []string{"server-a"})
		synctest.Wait()

		stopRequester.mu.Lock()
		sentStopCount := len(stopRequester.subjects)
		stopRequester.mu.Unlock()
		workflowRun.Wait()
		if sentStopCount != 0 {
			t.Fatalf("expected stop to be suppressed while the workflow runs, got %d stop requests", sentStopCount)
		}
	})
}
