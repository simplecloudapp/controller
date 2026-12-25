package communicator

import (
	"context"
	"controller-v2/internal/server"
	"controller-v2/internal/wideevent"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const manualWorkflowRequestTimeout = 2 * time.Minute

type natsWorkflowRequester interface {
	RequestWithContext(ctx context.Context, subject string, data []byte) (*natsgo.Msg, error)
}

type manualWorkflowAckResult struct {
	outcome     server.ManualWorkflowDispatchOutcome
	errorCode   string
	errorDetail string
}

// ManualWorkflowDispatcher dispatches manual workflow requests over NATS.
type ManualWorkflowDispatcher struct {
	natsRequester   natsWorkflowRequester
	inFlightTracker *InFlightTracker
	requestTimeout  time.Duration
}

// NewManualWorkflowDispatcher creates a dispatcher for manual workflow requests.
func NewManualWorkflowDispatcher(natsRequester natsWorkflowRequester, inFlightTracker *InFlightTracker) *ManualWorkflowDispatcher {
	return &ManualWorkflowDispatcher{
		natsRequester:   natsRequester,
		inFlightTracker: inFlightTracker,
		requestTimeout:  manualWorkflowRequestTimeout,
	}
}

// DispatchManualWorkflowRequests sends valid requests and returns their outcomes.
func (d *ManualWorkflowDispatcher) DispatchManualWorkflowRequests(
	ctx context.Context,
	networkID string,
	requests []server.ManualWorkflowDispatchRequest,
) []server.ManualWorkflowDispatchOutcome {
	normalized := normalizeManualWorkflowRequests(requests)
	if networkID == "" || len(normalized) == 0 {
		return nil
	}

	outcomes := make([]server.ManualWorkflowDispatchOutcome, len(normalized))

	var waitGroup sync.WaitGroup
	for i := range normalized {
		request := normalized[i]
		waitGroup.Add(1)
		go func(idx int) {
			defer waitGroup.Done()
			outcomes[idx] = d.dispatchManualWorkflowRequest(ctx, networkID, request)
		}(i)
	}

	waitGroup.Wait()
	return outcomes
}

func normalizeManualWorkflowRequests(requests []server.ManualWorkflowDispatchRequest) []server.ManualWorkflowDispatchRequest {
	seen := make(map[string]struct{}, len(requests))
	normalized := make([]server.ManualWorkflowDispatchRequest, 0, len(requests))

	for _, request := range requests {
		if !isValidManualWorkflowRequest(request) {
			continue
		}
		if _, exists := seen[request.ServerID]; exists {
			continue
		}
		seen[request.ServerID] = struct{}{}
		normalized = append(normalized, request)
	}

	return normalized
}

func isValidManualWorkflowRequest(request server.ManualWorkflowDispatchRequest) bool {
	return request.ServerID != "" &&
		request.ServerhostID != "" &&
		request.WorkflowID != "" &&
		request.Scope != pb.ManualWorkflowScope_MANUAL_WORKFLOW_SCOPE_UNSPECIFIED &&
		request.StartRequest != nil
}

func (d *ManualWorkflowDispatcher) dispatchManualWorkflowRequest(
	ctx context.Context,
	networkID string,
	request server.ManualWorkflowDispatchRequest,
) server.ManualWorkflowDispatchOutcome {
	outcome := server.ManualWorkflowDispatchOutcome{
		ServerID: request.ServerID,
	}

	if !d.inFlightTracker.MarkInFlight(networkID, request.ServerID) {
		outcome.ErrorMessage = "workflow dispatch already in flight for server"
		return outcome
	}
	defer d.inFlightTracker.MarkComplete(networkID, request.ServerID)

	if !d.inFlightTracker.TryAcquireSlot(networkID, requestSlotAcquireTimeout) {
		emitSlotTimeoutEvent(networkID, request.ServerID)
		outcome.ErrorMessage = "workflow dispatch timed out while waiting for execution slot"
		return outcome
	}
	defer d.inFlightTracker.ReleaseSlot(networkID)

	return d.sendManualWorkflowRequest(ctx, networkID, request)
}

func (d *ManualWorkflowDispatcher) sendManualWorkflowRequest(
	ctx context.Context,
	networkID string,
	request server.ManualWorkflowDispatchRequest,
) server.ManualWorkflowDispatchOutcome {
	outcome := server.ManualWorkflowDispatchOutcome{
		ServerID: request.ServerID,
	}

	subject := manualWorkflowSubject(networkID, request.ServerhostID)

	event := newManualWorkflowRequestEvent(networkID, subject, request)
	defer wideevent.Emit(event)

	workflowRequestBytes, err := marshalManualWorkflowRequest(request)
	if err != nil {
		event.SetError("marshal_workflow_request_failed", err.Error())
		outcome.ErrorMessage = "failed to encode workflow request"
		return outcome
	}

	msg, err := d.sendNatsWorkflowRequest(ctx, subject, workflowRequestBytes)
	if err != nil {
		if errors.Is(err, natsgo.ErrTimeout) {
			event.SetError("nats_timeout", "serverhost did not acknowledge workflow request in time")
			outcome.ErrorMessage = "serverhost did not acknowledge workflow request in time"
		} else {
			event.SetError("nats_request_failed", err.Error())
			outcome.ErrorMessage = "failed to send workflow request to serverhost"
		}
		return outcome
	}

	var ack pb.ExecuteManualWorkflowAcknowledgment
	if err := proto.Unmarshal(msg.Data, &ack); err != nil {
		event.SetError("unmarshal_ack_failed", err.Error())
		outcome.ErrorMessage = "failed to decode workflow acknowledgment"
		return outcome
	}
	event.Add(zap.Bool("accepted", ack.Accepted))
	event.Add(zap.Bool("success", ack.Success))
	event.Add(zap.Int64("duration_ms", ack.DurationMs))

	result := manualWorkflowOutcome(request, &ack)
	if result.errorCode != "" {
		event.SetError(result.errorCode, result.errorDetail)
		return result.outcome
	}

	event.SetSuccess()
	return result.outcome
}

func manualWorkflowSubject(networkID string, serverhostID string) string {
	return fmt.Sprintf("%s.serverhost.%s.workflow.manual", networkID, serverhostID)
}

func newManualWorkflowRequestEvent(
	networkID string,
	subject string,
	request server.ManualWorkflowDispatchRequest,
) *wideevent.WideEvent {
	event := wideevent.New("manual_workflow_request")
	event.Operation = "execute_manual_workflow"
	event.NetworkID = networkID
	event.ServerID = request.ServerID
	event.ServerhostID = request.ServerhostID
	event.Subject = subject
	event.Add(zap.String("workflow_id", request.WorkflowID))
	event.Add(zap.String("scope", request.Scope.String()))
	return event
}

func marshalManualWorkflowRequest(request server.ManualWorkflowDispatchRequest) ([]byte, error) {
	return proto.Marshal(&pb.ExecuteManualWorkflowRequest{
		ServerId:           request.ServerID,
		WorkflowId:         request.WorkflowID,
		Scope:              request.Scope,
		StartServerRequest: request.StartRequest,
	})
}

func manualWorkflowOutcome(
	request server.ManualWorkflowDispatchRequest,
	ack *pb.ExecuteManualWorkflowAcknowledgment,
) manualWorkflowAckResult {
	outcome := server.ManualWorkflowDispatchOutcome{ServerID: request.ServerID}
	if ack.ServerId != "" && ack.ServerId != request.ServerID {
		return manualWorkflowAckResult{
			outcome:     server.ManualWorkflowDispatchOutcome{ServerID: request.ServerID, ErrorMessage: "workflow acknowledgment server mismatch"},
			errorCode:   "ack_server_mismatch",
			errorDetail: fmt.Sprintf("ack server id %s does not match request server id %s", ack.ServerId, request.ServerID),
		}
	}
	if ack.WorkflowId != "" && ack.WorkflowId != request.WorkflowID {
		return manualWorkflowAckResult{
			outcome:     server.ManualWorkflowDispatchOutcome{ServerID: request.ServerID, ErrorMessage: "workflow acknowledgment workflow mismatch"},
			errorCode:   "ack_workflow_mismatch",
			errorDetail: fmt.Sprintf("ack workflow id %s does not match request workflow id %s", ack.WorkflowId, request.WorkflowID),
		}
	}
	if !ack.Accepted {
		outcome.ErrorMessage = workflowAckErrorMessage(ack.ErrorMessage)
		return manualWorkflowAckResult{outcome: outcome, errorCode: "request_rejected", errorDetail: ack.ErrorMessage}
	}
	if !ack.Success {
		outcome.Accepted = true
		outcome.DurationMs = ack.DurationMs
		outcome.ErrorMessage = workflowAckErrorMessage(ack.ErrorMessage)
		return manualWorkflowAckResult{outcome: outcome, errorCode: "workflow_execution_failed", errorDetail: ack.ErrorMessage}
	}
	outcome.Accepted = true
	outcome.Success = true
	outcome.DurationMs = ack.DurationMs
	return manualWorkflowAckResult{outcome: outcome}
}

func (d *ManualWorkflowDispatcher) sendNatsWorkflowRequest(ctx context.Context, channel string, data []byte) (*natsgo.Msg, error) {
	timeout := d.requestTimeout
	if timeout == 0 {
		timeout = manualWorkflowRequestTimeout
	}
	parentCtx := normalizeContext(ctx)
	reqCtx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	msg, err := d.natsRequester.RequestWithContext(reqCtx, channel, data)
	if isDispatcherRequestTimeout(parentCtx, reqCtx, err) {
		return nil, natsgo.ErrTimeout
	}
	return msg, err
}

func workflowAckErrorMessage(message string) string {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return "workflow execution was rejected by serverhost"
	}
	return trimmed
}
