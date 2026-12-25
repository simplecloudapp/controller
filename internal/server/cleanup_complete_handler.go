// Package server coordinates server lifecycle operations and event handling.
package server

import (
	"context"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/wideevent"
	"fmt"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

// CleanupCompleteHandler removes server records after host cleanup completes.
type CleanupCompleteHandler struct {
	scopeFactory networkscope.Factory
	publisher    *events.EventPublisher
}

// NewCleanupCompleteHandler creates a handler for cleanup-complete events.
func NewCleanupCompleteHandler(scopeFactory networkscope.Factory, publisher *events.EventPublisher) *CleanupCompleteHandler {
	return &CleanupCompleteHandler{
		scopeFactory: scopeFactory,
		publisher:    publisher,
	}
}

// Handle processes a cleanup-complete event within the specified network.
func (c *CleanupCompleteHandler) Handle(ctx context.Context, event *pb.InternalServerCleanupCompleteEvent, networkID string) error {
	scope, err := c.scopeFactory.ForNetwork(networkID)
	if err != nil {
		return err
	}

	scoped := cleanupCompleteScopedRequest{
		scope:     scope,
		publisher: c.publisher,
	}

	return scoped.handle(ctx, event)
}

type cleanupCompleteScopedRequest struct {
	scope     networkscope.NetworkScope
	publisher *events.EventPublisher
}

func (c *cleanupCompleteScopedRequest) handle(ctx context.Context, event *pb.InternalServerCleanupCompleteEvent) error {
	serverUUID, err := uuid.Parse(event.ServerId)
	if err != nil {
		return fmt.Errorf("invalid server ID: %w", err)
	}

	serverIDPg := pgtype.UUID{
		Bytes: serverUUID,
		Valid: true,
	}

	queries := c.scope.Queries()

	server, err := queries.GetServer(ctx, serverIDPg)
	if err != nil {
		return fmt.Errorf("failed to get server by unique ID: %w", err)
	}

	if server.PersistentServerID.Valid {
		return c.handlePersistentServerCleanup(ctx, &server, serverIDPg)
	}
	return c.handleEphemeralServerCleanup(ctx, &server, serverIDPg)
}

func (c *cleanupCompleteScopedRequest) handlePersistentServerCleanup(ctx context.Context, server *db.Server, serverIDPg pgtype.UUID) error {
	queries := c.scope.Queries()

	persistentServer, err := queries.GetPersistentServer(ctx, server.PersistentServerID)
	if err != nil {
		return fmt.Errorf("failed to get persistent server: %w", err)
	}

	config, err := FetchAndConvertPersistentServerConfig(ctx, queries, server, &persistentServer)
	if err != nil {
		return fmt.Errorf("failed to convert persistent server config: %w", err)
	}

	err = queries.DeleteServer(ctx, serverIDPg)
	if err != nil {
		return fmt.Errorf("failed to delete server: %w", err)
	}
	if wide := wideevent.FromContext(ctx); wide != nil {
		wide.PersistentServerID = server.PersistentServerID.String()
		wide.Add(
			zap.String("cleanup_type", "persistent"),
		)
	}

	c.publisher.ServerDeleted(c.scope.NetworkID(), server, nil, config)
	return nil
}

func (c *cleanupCompleteScopedRequest) handleEphemeralServerCleanup(ctx context.Context, server *db.Server, serverIDPg pgtype.UUID) error {
	queries := c.scope.Queries()
	configs, err := FetchConfigs(ctx, queries, server)
	if err != nil {
		return fmt.Errorf("fetch server configs: %w", err)
	}

	err = queries.DeleteServer(ctx, serverIDPg)
	if err != nil {
		return fmt.Errorf("failed to delete server: %w", err)
	}
	if wide := wideevent.FromContext(ctx); wide != nil {
		wide.Add(
			zap.String("cleanup_type", "ephemeral"),
		)
	}

	if configs != nil && configs.Group != nil {
		c.publisher.ServerDeleted(c.scope.NetworkID(), server, configs.Group, nil)
	}
	return nil
}
