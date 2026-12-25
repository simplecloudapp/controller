// Package communicator dispatches server lifecycle requests over NATS.
package communicator

import (
	"context"
	"controller-v2/internal/events"
	"controller-v2/internal/nats"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/server"
	"controller-v2/internal/wideevent"
	"errors"
	"fmt"
	"time"

	controllerv2 "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// ServerHostCommunicator sends reconciled server changes to server hosts.
type ServerHostCommunicator interface {
	CommunicateChanges(
		ctx context.Context,
		scope networkscope.NetworkScope,
		serverIDsToStop []string,
		startRequests []server.StartRequestAndHost,
	)
}

// NatsServerHostCommunicator dispatches server start and stop requests over NATS.
type NatsServerHostCommunicator struct {
	natsManager       *nats.ConnectionManager
	publisher         *events.EventPublisher
	inFlightTracker   *InFlightTracker
	stopReqDispatcher server.StopRequestDispatcher
}

// NewNatsServerHostCommunicator creates a NATS-backed server host communicator.
func NewNatsServerHostCommunicator(
	natsManager *nats.ConnectionManager,
	publisher *events.EventPublisher,
	inFlightTracker *InFlightTracker,
	stopReqDispatcher server.StopRequestDispatcher,
) *NatsServerHostCommunicator {
	return &NatsServerHostCommunicator{
		natsManager:       natsManager,
		publisher:         publisher,
		inFlightTracker:   inFlightTracker,
		stopReqDispatcher: stopReqDispatcher,
	}
}

// CommunicateChanges dispatches the requested server stops and starts.
func (s *NatsServerHostCommunicator) CommunicateChanges(
	ctx context.Context,
	scope networkscope.NetworkScope,
	serverIDsToStop []string,
	startRequests []server.StartRequestAndHost,
) {
	ctx = normalizeContext(ctx)
	networkID, err := networkIDFromScope(scope)
	if err != nil {
		return
	}

	s.dispatchStopRequests(ctx, networkID, serverIDsToStop)

	for _, startRequest := range startRequests {
		s.dispatchStartRequest(ctx, scope, networkID, startRequest)
	}
}

func (s *NatsServerHostCommunicator) dispatchStopRequests(ctx context.Context, networkID string, serverIDs []string) {
	s.stopReqDispatcher.DispatchStopRequests(ctx, networkID, serverIDs)
}

func (s *NatsServerHostCommunicator) dispatchStartRequest(ctx context.Context, scope networkscope.NetworkScope, networkID string, startRequest server.StartRequestAndHost) {
	serverID := startRequest.Request.ServerId

	s.inFlightTracker.DispatchWithSlot(
		ctx,
		networkID,
		serverID,
		func(actionCtx context.Context) {
			s.sendStartToServerhost(actionCtx, scope, networkID, startRequest)
		},
	)
}

func (s *NatsServerHostCommunicator) sendStartToServerhost(ctx context.Context, scope networkscope.NetworkScope, networkID string, startRequest server.StartRequestAndHost) {
	host := startRequest.Host
	serverID := startRequest.Request.ServerId
	hostID := host.ID.String()
	channelName := fmt.Sprintf("%s.serverhost.%s.start", networkID, hostID)

	event := wideevent.New("server_start_request")
	event.Operation = "start_server"
	event.NetworkID = networkID
	event.ServerID = serverID
	event.ServerhostID = hostID
	event.Subject = channelName
	defer wideevent.Emit(event)

	bytes, err := proto.Marshal(startRequest.Request)
	if err != nil {
		event.SetError("marshal_failed", err.Error())
		return
	}

	msg, err := s.sendNatsRequest(ctx, channelName, bytes)
	if err != nil {
		if errors.Is(err, natsgo.ErrTimeout) {
			event.SetError("nats_timeout", "host may be unresponsive")
		} else {
			event.SetError("nats_request_failed", err.Error())
		}
		return
	}

	ack, err := s.unmarshalStartAcknowledgment(msg.Data)
	if err != nil {
		event.SetError("unmarshal_failed", err.Error())
		return
	}
	event.Add(zap.Bool("accepted", ack.Accepted))

	if !ack.Accepted {
		event.SetError("request_rejected", ack.ErrorMessage)
		return
	}

	if ack.ServerId != serverID {
		event.SetError("ack_identity_mismatch", "acknowledgment server ID does not match start request")
		return
	}

	transitioned, err := s.updateServerStateToPreparing(ctx, scope, serverID)
	if err != nil {
		event.SetError("state_update_failed", err.Error())
		return
	}
	event.Add(zap.Bool("transitioned", transitioned))
	event.SetSuccess()
	if transitioned {
		event.SetStateTransition(util.ServerStateQueued, util.ServerStatePreparing)
	}
	// Lifecycle updates can beat the ACK; accepted starts still need their callbacks.
	s.publishServerStartedEvent(ctx, scope, serverID, networkID)
}

func (s *NatsServerHostCommunicator) sendNatsRequest(ctx context.Context, channel string, data []byte) (*natsgo.Msg, error) {
	ctx, cancel := context.WithTimeout(normalizeContext(ctx), 10*time.Second)
	defer cancel()

	return s.natsManager.RequestWithContext(ctx, channel, data)
}

func (s *NatsServerHostCommunicator) unmarshalStartAcknowledgment(data []byte) (*controllerv2.StartServerAcknowledgment, error) {
	var ack controllerv2.StartServerAcknowledgment
	if err := proto.Unmarshal(data, &ack); err != nil {
		return nil, fmt.Errorf("failed to unmarshal acknowledgment: %w", err)
	}
	return &ack, nil
}

func (s *NatsServerHostCommunicator) publishServerStartedEvent(ctx context.Context, scope networkscope.NetworkScope, serverID, networkID string) {
	serverUUID, err := parseUUID(serverID)
	if err != nil {
		return
	}

	ctx = normalizeContext(ctx)
	serverRecord, err := scope.Queries().GetServer(ctx, serverUUID)
	if err != nil {
		return
	}

	configs, err := server.FetchConfigs(ctx, scope.Queries(), &serverRecord)
	if err != nil || configs == nil {
		return
	}

	if configs.Persistent != nil {
		s.publisher.ServerStartedWithPersistent(networkID, &serverRecord, configs.Persistent)
		s.publisher.PersistentServerStarted(networkID, &serverRecord, configs.Persistent)
	} else if configs.Group != nil {
		s.publisher.ServerStarted(networkID, &serverRecord, configs.Group)
	}
}

func (s *NatsServerHostCommunicator) updateServerStateToPreparing(ctx context.Context, scope networkscope.NetworkScope, serverID string) (bool, error) {
	serverUUID, err := parseUUID(serverID)
	if err != nil {
		return false, fmt.Errorf("invalid server ID: %w", err)
	}

	transitioned, err := scope.Queries().TransitionServerQueuedToPreparing(ctx, serverUUID)
	if err != nil {
		return false, fmt.Errorf("failed to update server state: %w", err)
	}

	return transitioned, nil
}

// StartCleanup periodically removes the trackers of networks without active requests.
func (s *NatsServerHostCommunicator) StartCleanup() {
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()

		for range ticker.C {
			s.inFlightTracker.RemoveIdleNetworkTrackers()
		}
	}()
}

func parseUUID(s string) (pgtype.UUID, error) {
	parsedUUID, err := uuid.Parse(s)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return pgtype.UUID{
		Bytes: parsedUUID,
		Valid: true,
	}, nil
}

func networkIDFromScope(scope networkscope.NetworkScope) (string, error) {
	networkID := scope.NetworkID()
	if networkID == "" {
		return "", fmt.Errorf("invalid network ID")
	}
	return networkID, nil
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		panic("nil context")
	}
	return ctx
}
