package server

import (
	"context"
	"controller-v2/internal/cache"
	"controller-v2/internal/events"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/wideevent"
	"fmt"

	controllerv2 "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

// StartingHandler records a server's transition from preparing to starting.
type StartingHandler struct {
	scopeFactory  networkscope.Factory
	publisher     *events.EventPublisher
	metadataStore cache.MetadataStore
}

// NewStartingHandler creates a handler for server-starting events.
func NewStartingHandler(scopeFactory networkscope.Factory, publisher *events.EventPublisher, metadataStore cache.MetadataStore) *StartingHandler {
	return &StartingHandler{
		scopeFactory:  scopeFactory,
		publisher:     publisher,
		metadataStore: metadataStore,
	}
}

// Handle processes a server-starting event within the specified network.
func (s *StartingHandler) Handle(ctx context.Context, event *controllerv2.InternalServerStartingEvent, networkID string) error {
	scope, err := s.scopeFactory.ForNetwork(networkID)
	if err != nil {
		return err
	}

	scoped := startingScopedRequest{
		scope:         scope,
		publisher:     s.publisher,
		metadataStore: s.metadataStore,
	}

	return scoped.handle(ctx, event)
}

type startingScopedRequest struct {
	scope         networkscope.NetworkScope
	publisher     *events.EventPublisher
	metadataStore cache.MetadataStore
}

func (s *startingScopedRequest) handle(ctx context.Context, event *controllerv2.InternalServerStartingEvent) error {
	if wide := wideevent.FromContext(ctx); wide != nil {
		wide.Add(
			zap.String("ip", event.Ip),
			zap.Int32("port", event.Port),
		)
	}
	serverUUID, err := uuid.Parse(event.ServerId)
	if err != nil {
		return fmt.Errorf("invalid server ID: %w", err)
	}

	serverIDPg := pgtype.UUID{
		Bytes: serverUUID,
		Valid: true,
	}

	queries := s.scope.Queries()

	server, err := queries.GetServer(ctx, serverIDPg)
	if err != nil {
		return fmt.Errorf("failed to get server by unique ID: %w", err)
	}
	if !isStartingEventState(server.State) {
		if wide := wideevent.FromContext(ctx); wide != nil {
			wide.Add(zap.String("transition_skip_reason", "ineligible_loaded_state"))
		}
		return nil
	}

	portPg := pgtype.Int8{
		Int64: int64(event.Port),
		Valid: true,
	}

	ipPg := pgtype.Text{
		String: event.Ip,
		Valid:  true,
	}

	configs, err := FetchConfigs(ctx, queries, &server)
	if err != nil {
		return fmt.Errorf("fetch server configs: %w", err)
	}

	updatedServer, transitioned, err := queries.UpdateServerToStarting(ctx, serverIDPg, ipPg, portPg)
	if err != nil {
		return fmt.Errorf("failed to update server to starting: %w", err)
	}
	if !transitioned {
		if wide := wideevent.FromContext(ctx); wide != nil {
			wide.Add(zap.String("transition_skip_reason", "state_changed_before_transition"))
		}
		return nil
	}

	_ = s.metadataStore.DeleteServerMetadata(ctx, event.ServerId)
	if wide := wideevent.FromContext(ctx); wide != nil {
		wide.SetStateTransition(server.State, util.ServerStateStarting)
	}

	if configs != nil {
		s.publisher.ServerStateChanged(updatedServer.McNetworkID.String(), &updatedServer, configs.Base, configs.Group, configs.Persistent,
			ConvertStateStringToProto(server.State),
			controllerv2.ServerState_SERVER_STATE_STARTING)
	}

	return nil
}

func isStartingEventState(state string) bool {
	return state == util.ServerStateQueued ||
		state == util.ServerStatePreparing ||
		state == util.ServerStateStarting
}
