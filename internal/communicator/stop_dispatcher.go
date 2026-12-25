package communicator

import (
	"context"
	"controller-v2/internal/wideevent"
	"errors"
	"fmt"
	"time"

	controllerv2 "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

type natsRequester interface {
	RequestWithContext(ctx context.Context, subject string, data []byte) (*natsgo.Msg, error)
}

// StopRequestDispatcher dispatches server stop requests over NATS.
type StopRequestDispatcher struct {
	natsRequester   natsRequester
	inFlightTracker *InFlightTracker
	requestTimeout  time.Duration
}

// NewStopRequestDispatcher creates a dispatcher for server stop requests.
func NewStopRequestDispatcher(natsRequester natsRequester, inFlightTracker *InFlightTracker) *StopRequestDispatcher {
	return &StopRequestDispatcher{
		natsRequester:   natsRequester,
		inFlightTracker: inFlightTracker,
		requestTimeout:  10 * time.Second,
	}
}

// DispatchStopRequests sends one stop request for each unique server ID.
func (d *StopRequestDispatcher) DispatchStopRequests(ctx context.Context, networkID string, serverIDs []string) {
	serverIDs = normalizeServerIDs(serverIDs)
	if networkID == "" || len(serverIDs) == 0 {
		return
	}

	// Current wire contract is one stop command per server subject.
	for _, serverID := range serverIDs {
		d.dispatchStopRequest(ctx, networkID, serverID)
	}
}

func normalizeServerIDs(serverIDs []string) []string {
	seen := make(map[string]struct{}, len(serverIDs))
	normalized := make([]string, 0, len(serverIDs))

	for _, serverID := range serverIDs {
		if serverID == "" {
			continue
		}
		if _, exists := seen[serverID]; exists {
			continue
		}
		seen[serverID] = struct{}{}
		normalized = append(normalized, serverID)
	}

	return normalized
}

func (d *StopRequestDispatcher) dispatchStopRequest(ctx context.Context, networkID, serverID string) {
	d.inFlightTracker.DispatchWithSlot(
		ctx,
		networkID,
		serverID,
		func(actionCtx context.Context) {
			d.sendServerStopRequest(actionCtx, networkID, serverID)
		},
	)
}

func (d *StopRequestDispatcher) sendServerStopRequest(ctx context.Context, networkID, serverID string) {
	channelName := fmt.Sprintf("%s.server.%s.stop", networkID, serverID)

	event := wideevent.New("server_stop_request")
	event.Operation = "stop_server"
	event.NetworkID = networkID
	event.ServerID = serverID
	event.Subject = channelName
	defer wideevent.Emit(event)

	msg, err := d.sendNatsStopRequest(ctx, channelName)
	if err != nil {
		if errors.Is(err, natsgo.ErrTimeout) {
			// Timeout on stop is not an error - server may already be stopped.
			event.SetSuccess()
			event.Add(zap.Bool("timeout", true))
		} else {
			event.SetError("nats_request_failed", err.Error())
		}
		return
	}

	var ack controllerv2.StopServerAcknowledgment
	if err := proto.Unmarshal(msg.Data, &ack); err != nil {
		event.SetError("unmarshal_failed", err.Error())
		return
	}
	event.Add(zap.Bool("accepted", ack.Accepted))

	if !ack.Accepted {
		event.SetError("request_rejected", ack.ErrorMessage)
		return
	}

	event.SetSuccess()
}

func (d *StopRequestDispatcher) sendNatsStopRequest(ctx context.Context, channel string) (*natsgo.Msg, error) {
	timeout := d.requestTimeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	parentCtx := normalizeContext(ctx)
	requestCtx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	msg, err := d.natsRequester.RequestWithContext(requestCtx, channel, []byte{})
	if isDispatcherRequestTimeout(parentCtx, requestCtx, err) {
		return nil, natsgo.ErrTimeout
	}
	return msg, err
}

func isDispatcherRequestTimeout(parentCtx, requestCtx context.Context, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) &&
		errors.Is(requestCtx.Err(), context.DeadlineExceeded) &&
		parentCtx.Err() == nil
}
