package communicator

import (
	"context"
	"sync"
	"testing"

	"controller-v2/internal/server"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	natsgo "github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

type workflowNATSCall struct {
	subject string
	data    []byte
}

type recordingWorkflowRequester struct {
	mu       sync.Mutex
	calls    []workflowNATSCall
	response *natsgo.Msg
}

func (r *recordingWorkflowRequester) RequestWithContext(
	_ context.Context,
	subject string,
	data []byte,
) (*natsgo.Msg, error) {
	r.mu.Lock()
	r.calls = append(r.calls, workflowNATSCall{
		subject: subject,
		data:    append([]byte(nil), data...),
	})
	r.mu.Unlock()
	return r.response, nil
}

func (r *recordingWorkflowRequester) recordedCalls() []workflowNATSCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]workflowNATSCall(nil), r.calls...)
}

func TestManualWorkflowDispatcher_SendsTheRequestUnchangedToTheServerhostSubject(t *testing.T) {
	t.Parallel()

	networkID := "network-a"
	serverID := "server-a"
	serverhostID := "serverhost-a"
	workflowID := "manual.workflow-a"
	scope := pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_SERVER
	baseConfig := &pb.BaseServerConfig{
		Name: "config-a",
		SourceConfig: &pb.SourceConfig{
			SourceType: pb.SourceType_SOURCE_TYPE_BLUEPRINT,
			Source: &pb.SourceConfig_Blueprint{
				Blueprint: &pb.BlueprintConfig{BlueprintId: "blueprint-server"},
			},
		},
		Properties: map[string]string{"config": "base"},
	}
	startRequest := &pb.StartServerRequest{
		McNetworkId: networkID,
		ServerId:    serverID,
		ServerConfig: &pb.StartServerRequest_ServerGroup{
			ServerGroup: &pb.ServerGroupConfig{BaseConfig: baseConfig},
		},
		NumericalId: 10,
		Properties:  map[string]string{"forwarded": "exactly"},
	}
	request := server.ManualWorkflowDispatchRequest{
		ServerID:     serverID,
		ServerhostID: serverhostID,
		WorkflowID:   workflowID,
		Scope:        scope,
		StartRequest: startRequest,
	}
	expectedProto := &pb.ExecuteManualWorkflowRequest{
		ServerId:           serverID,
		WorkflowId:         workflowID,
		Scope:              scope,
		StartServerRequest: startRequest,
	}
	requester := &recordingWorkflowRequester{
		response: workflowAckMessage(t, serverID, workflowID, true, true, "", 321),
	}
	dispatcher := NewManualWorkflowDispatcher(requester, NewInFlightTracker(1))

	outcomes := dispatcher.DispatchManualWorkflowRequests(context.Background(), networkID, []server.ManualWorkflowDispatchRequest{request})

	if len(outcomes) != 1 || !outcomes[0].Accepted || !outcomes[0].Success || outcomes[0].DurationMs != 321 {
		t.Fatalf("unexpected dispatch outcomes: %+v", outcomes)
	}
	calls := requester.recordedCalls()
	if len(calls) != 1 {
		t.Fatalf("expected one NATS request, got %d", len(calls))
	}
	expectedSubject := networkID + ".serverhost." + serverhostID + ".workflow.manual"
	if calls[0].subject != expectedSubject {
		t.Fatalf("subject = %q, want %q", calls[0].subject, expectedSubject)
	}
	var gotProto pb.ExecuteManualWorkflowRequest
	if err := proto.Unmarshal(calls[0].data, &gotProto); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	if !proto.Equal(&gotProto, expectedProto) {
		t.Fatalf("request proto mismatch:\ngot  %v\nwant %v", &gotProto, expectedProto)
	}
}

func TestManualWorkflowDispatcher_InvalidRequestsDoNotSend(t *testing.T) {
	t.Parallel()

	valid := server.ManualWorkflowDispatchRequest{
		ServerID:     "server-a",
		ServerhostID: "host-a",
		WorkflowID:   "manual.cleanup",
		Scope:        pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_SERVER,
		StartRequest: &pb.StartServerRequest{ServerId: "server-a"},
	}
	tests := []struct {
		name      string
		networkID string
		mutate    func(*server.ManualWorkflowDispatchRequest)
	}{
		{name: "missing network", networkID: "", mutate: func(*server.ManualWorkflowDispatchRequest) {}},
		{name: "missing server", networkID: "network-a", mutate: func(request *server.ManualWorkflowDispatchRequest) { request.ServerID = "" }},
		{name: "missing serverhost", networkID: "network-a", mutate: func(request *server.ManualWorkflowDispatchRequest) { request.ServerhostID = "" }},
		{name: "missing workflow", networkID: "network-a", mutate: func(request *server.ManualWorkflowDispatchRequest) { request.WorkflowID = "" }},
		{name: "unspecified scope", networkID: "network-a", mutate: func(request *server.ManualWorkflowDispatchRequest) {
			request.Scope = pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_UNSPECIFIED
		}},
		{name: "missing start request", networkID: "network-a", mutate: func(request *server.ManualWorkflowDispatchRequest) { request.StartRequest = nil }},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			request := valid
			test.mutate(&request)
			requester := &recordingWorkflowRequester{}
			dispatcher := NewManualWorkflowDispatcher(requester, NewInFlightTracker(1))

			outcomes := dispatcher.DispatchManualWorkflowRequests(
				context.Background(),
				test.networkID,
				[]server.ManualWorkflowDispatchRequest{request},
			)

			if outcomes != nil {
				t.Fatalf("expected nil outcomes, got %+v", outcomes)
			}
			if calls := requester.recordedCalls(); len(calls) != 0 {
				t.Fatalf("expected no NATS requests, got %d", len(calls))
			}
		})
	}
}

func TestManualWorkflowOutcome_PreservesAcknowledgmentSemantics(t *testing.T) {
	t.Parallel()

	request := server.ManualWorkflowDispatchRequest{
		ServerID:   "server-a",
		WorkflowID: "manual.cleanup",
	}
	tests := []struct {
		name        string
		ack         *pb.ExecuteManualWorkflowAcknowledgment
		wantOutcome server.ManualWorkflowDispatchOutcome
		wantCode    string
		wantDetail  string
	}{
		{
			name: "success",
			ack: &pb.ExecuteManualWorkflowAcknowledgment{
				ServerId: "server-a", WorkflowId: "manual.cleanup", Accepted: true, Success: true, DurationMs: 42,
			},
			wantOutcome: server.ManualWorkflowDispatchOutcome{ServerID: "server-a", Accepted: true, Success: true, DurationMs: 42},
		},
		{
			name:        "server mismatch",
			ack:         &pb.ExecuteManualWorkflowAcknowledgment{ServerId: "server-b"},
			wantOutcome: server.ManualWorkflowDispatchOutcome{ServerID: "server-a", ErrorMessage: "workflow acknowledgment server mismatch"},
			wantCode:    "ack_server_mismatch",
			wantDetail:  "ack server id server-b does not match request server id server-a",
		},
		{
			name:        "workflow mismatch",
			ack:         &pb.ExecuteManualWorkflowAcknowledgment{ServerId: "server-a", WorkflowId: "manual.other"},
			wantOutcome: server.ManualWorkflowDispatchOutcome{ServerID: "server-a", ErrorMessage: "workflow acknowledgment workflow mismatch"},
			wantCode:    "ack_workflow_mismatch",
			wantDetail:  "ack workflow id manual.other does not match request workflow id manual.cleanup",
		},
		{
			name:        "rejected with trimmed detail",
			ack:         &pb.ExecuteManualWorkflowAcknowledgment{ServerId: "server-a", WorkflowId: "manual.cleanup", ErrorMessage: "  denied  "},
			wantOutcome: server.ManualWorkflowDispatchOutcome{ServerID: "server-a", ErrorMessage: "denied"},
			wantCode:    "request_rejected",
			wantDetail:  "  denied  ",
		},
		{
			name:        "rejected without detail",
			ack:         &pb.ExecuteManualWorkflowAcknowledgment{ServerId: "server-a", WorkflowId: "manual.cleanup"},
			wantOutcome: server.ManualWorkflowDispatchOutcome{ServerID: "server-a", ErrorMessage: "workflow execution was rejected by serverhost"},
			wantCode:    "request_rejected",
		},
		{
			name: "execution failure",
			ack: &pb.ExecuteManualWorkflowAcknowledgment{
				ServerId: "server-a", WorkflowId: "manual.cleanup", Accepted: true, ErrorMessage: "  step failed  ", DurationMs: 99,
			},
			wantOutcome: server.ManualWorkflowDispatchOutcome{
				ServerID: "server-a", Accepted: true, DurationMs: 99, ErrorMessage: "step failed",
			},
			wantCode:   "workflow_execution_failed",
			wantDetail: "  step failed  ",
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := manualWorkflowOutcome(request, test.ack)
			if got.outcome != test.wantOutcome || got.errorCode != test.wantCode || got.errorDetail != test.wantDetail {
				t.Fatalf("result = %+v, want outcome=%+v code=%q detail=%q", got, test.wantOutcome, test.wantCode, test.wantDetail)
			}
		})
	}
}

func workflowAckMessage(
	t *testing.T,
	serverID string,
	workflowID string,
	accepted bool,
	success bool,
	errorMessage string,
	durationMS int64,
) *natsgo.Msg {
	t.Helper()
	data, err := proto.Marshal(&pb.ExecuteManualWorkflowAcknowledgment{
		ServerId:     serverID,
		WorkflowId:   workflowID,
		Accepted:     accepted,
		Success:      success,
		ErrorMessage: errorMessage,
		DurationMs:   durationMS,
	})
	if err != nil {
		t.Fatalf("marshal acknowledgment: %v", err)
	}
	return &natsgo.Msg{Data: data}
}
