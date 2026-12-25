package server

import (
	"context"
	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/wideevent"
	"fmt"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

// StoppedHandler records stopped servers and initiates their cleanup phase.
type StoppedHandler struct {
	scopeFactory  networkscope.Factory
	publisher     *events.EventPublisher
	metadataStore cache.MetadataStore
}

// NewStoppedHandler creates a handler for server-stopped events.
func NewStoppedHandler(scopeFactory networkscope.Factory, publisher *events.EventPublisher, metadataStore cache.MetadataStore) *StoppedHandler {
	return &StoppedHandler{
		scopeFactory:  scopeFactory,
		publisher:     publisher,
		metadataStore: metadataStore,
	}
}

// Handle processes a server-stopped event within the specified network.
func (s *StoppedHandler) Handle(ctx context.Context, event *pb.InternalServerStoppedEvent, networkID string) error {
	scope, err := s.scopeFactory.ForNetwork(networkID)
	if err != nil {
		return err
	}

	scoped := stoppedScopedRequest{
		scope:         scope,
		publisher:     s.publisher,
		metadataStore: s.metadataStore,
	}

	return scoped.handle(ctx, event)
}

type stoppedScopedRequest struct {
	scope         networkscope.NetworkScope
	publisher     *events.EventPublisher
	metadataStore cache.MetadataStore
}

func (s *stoppedScopedRequest) handle(ctx context.Context, event *pb.InternalServerStoppedEvent) error {
	if wide := wideevent.FromContext(ctx); wide != nil {
		wide.Add(
			zap.Int32("exit_code", event.ExitCode),
			zap.Bool("crashed", event.Crashed),
			zap.String("reason", event.Reason),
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

	if server.State == util.ServerStateCleanup {
		return nil
	}

	if server.PersistentServerID.Valid {
		return s.handlePersistentServerStopped(ctx, &server, event, serverIDPg)
	}
	return s.handleEphemeralServerStopped(ctx, &server, event, serverIDPg)
}

func (s *stoppedScopedRequest) handlePersistentServerStopped(ctx context.Context, server *db.Server, event *pb.InternalServerStoppedEvent, serverIDPg pgtype.UUID) error {
	queries := s.scope.Queries()

	persistentServer, err := queries.GetPersistentServer(ctx, server.PersistentServerID)
	if err != nil {
		return fmt.Errorf("failed to get persistent server: %w", err)
	}

	config, err := FetchAndConvertPersistentServerConfig(ctx, queries, server, &persistentServer)
	if err != nil {
		return fmt.Errorf("failed to convert persistent server config: %w", err)
	}

	if err := queries.UpdateServerState(ctx, serverIDPg, util.ServerStateCleanup); err != nil {
		return fmt.Errorf("failed to change state for server: %w", err)
	}

	s.publisher.ServerStoppedWithPersistent(s.scope.NetworkID(), server, config, event.Reason, event.Crashed, event.ExitCode)
	s.publisher.PersistentServerStopped(s.scope.NetworkID(), server, config, event.Reason, event.Crashed, event.ExitCode)

	_ = s.metadataStore.DeleteServerMetadata(ctx, event.ServerId)
	if wide := wideevent.FromContext(ctx); wide != nil {
		wide.PersistentServerID = server.PersistentServerID.String()
		wide.SetStateTransition(server.State, util.ServerStateCleanup)
		wide.Add(zap.String("cleanup_type", "persistent"))
	}

	return nil
}

func (s *stoppedScopedRequest) handleEphemeralServerStopped(ctx context.Context, server *db.Server, event *pb.InternalServerStoppedEvent, serverIDPg pgtype.UUID) error {
	queries := s.scope.Queries()

	configs, err := FetchConfigs(ctx, queries, server)
	if err != nil {
		return fmt.Errorf("fetch server configs: %w", err)
	}

	if err := queries.UpdateServerState(ctx, serverIDPg, util.ServerStateCleanup); err != nil {
		return fmt.Errorf("failed to change state for server: %w", err)
	}

	if configs != nil && configs.Group != nil {
		s.publisher.ServerStopped(s.scope.NetworkID(), server, configs.Group, event.Reason, event.Crashed, event.ExitCode)
	}

	_ = s.metadataStore.DeleteServerMetadata(ctx, event.ServerId)
	if wide := wideevent.FromContext(ctx); wide != nil {
		wide.SetStateTransition(server.State, util.ServerStateCleanup)
		wide.Add(zap.String("cleanup_type", "ephemeral"))
	}

	return nil
}
