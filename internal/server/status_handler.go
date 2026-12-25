package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/events"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/telemetry"
	"controller-v2/internal/wideevent"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// StatusHandler processes server status reports and updates metrics and lifecycle state.
type StatusHandler struct {
	scopeFactory   networkscope.Factory
	metricsStore   cache.MetricsStore
	metadataStore  cache.MetadataStore
	publisher      *events.EventPublisher
	telemetry      telemetry.Telemetry
	metadataLookup func(context.Context, networkscope.NetworkScope, cache.MetadataStore, uuid.UUID, *db.Server) *cache.ServerMetadata
}

// NewStatusHandler creates a handler for server status reports.
func NewStatusHandler(
	scopeFactory networkscope.Factory,
	metricsStore cache.MetricsStore,
	metadataStore cache.MetadataStore,
	publisher *events.EventPublisher,
	telemetry telemetry.Telemetry,
) *StatusHandler {
	return &StatusHandler{
		scopeFactory:   scopeFactory,
		metricsStore:   metricsStore,
		metadataStore:  metadataStore,
		publisher:      publisher,
		telemetry:      telemetry,
		metadataLookup: GetOrFetchServerMetadata,
	}
}

// Handle validates and processes a server status report from NATS.
func (s *StatusHandler) Handle(ctx context.Context, status *pb.ServerStatusEvent, msg *natsgo.Msg) error {
	networkID, subjectServerID, err := parseServerStatusSubject(msg.Subject)
	if err != nil {
		ackErr := sendStatusAck(msg, status.ServerId, false, "invalid subject")
		return errors.Join(err, ackErr)
	}

	scope, err := s.scopeFactory.ForNetwork(networkID)
	if err != nil {
		ackErr := sendStatusAck(msg, status.ServerId, false, "invalid network id")
		return errors.Join(err, ackErr)
	}

	scoped := statusScopedRequest{
		receivedAt:     time.Now(),
		scope:          scope,
		metricsStore:   s.metricsStore,
		metadataStore:  s.metadataStore,
		publisher:      s.publisher,
		telemetry:      s.telemetry,
		metadataLookup: s.metadataLookup,
	}

	return scoped.handle(ctx, status, msg, subjectServerID)
}

type statusScopedRequest struct {
	receivedAt     time.Time
	scope          networkscope.NetworkScope
	metricsStore   cache.MetricsStore
	metadataStore  cache.MetadataStore
	publisher      *events.EventPublisher
	telemetry      telemetry.Telemetry
	metadataLookup func(context.Context, networkscope.NetworkScope, cache.MetadataStore, uuid.UUID, *db.Server) *cache.ServerMetadata
}

func (s *statusScopedRequest) handle(ctx context.Context, status *pb.ServerStatusEvent, msg *natsgo.Msg, subjectServerID string) error {
	if subjectServerID != status.ServerId {
		ackErr := sendStatusAck(msg, status.ServerId, false, "server id does not match subject")
		return errors.Join(fmt.Errorf("server id mismatch: subject=%s payload=%s", subjectServerID, status.ServerId), ackErr)
	}

	serverID, err := uuid.Parse(status.ServerId)
	if err != nil {
		ackErr := sendStatusAck(msg, status.ServerId, false, fmt.Sprintf("invalid server ID: %v", err))
		return errors.Join(fmt.Errorf("parse server ID: %w", err), ackErr)
	}

	snapshot, err := s.scope.Queries().GetServerStatusSnapshot(ctx, uuidToPgtype(serverID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			ackErr := sendStatusAck(msg, status.ServerId, false, "server not found")
			return errors.Join(fmt.Errorf("server not found: %s", serverID), ackErr)
		}
		return fmt.Errorf("get server status snapshot by unique ID: %w", err)
	}

	if isPreStartingState(snapshot.State) {
		return sendStatusAck(msg, status.ServerId, true, "")
	}

	if err := s.process(ctx, serverID, snapshot, status); err != nil {
		return err
	}

	if err := sendStatusAck(msg, status.ServerId, true, ""); err != nil {
		return err
	}
	return nil
}

func (s *statusScopedRequest) process(ctx context.Context, serverID uuid.UUID, snapshot db.GetServerStatusSnapshotByIDAndNetworkRow, status *pb.ServerStatusEvent) error {
	if event := wideevent.FromContext(ctx); event != nil {
		event.Add(
			zap.String("server_state", snapshot.State),
			zap.Int("player_count", int(status.Ping.GetPlayerCount())),
			zap.Bool("ping_successful", status.Ping != nil && status.Ping.Successful),
		)
	}

	if err := s.tryTransitionToAvailable(ctx, snapshot, status); err != nil {
		return err
	}

	metrics, stored, err := s.updateMetrics(ctx, serverID, snapshot.State, status)
	if err != nil {
		return err
	}

	if stored {
		s.recordTelemetry(ctx, serverID, snapshot, metrics)
	}

	return nil
}

// updateMetrics stores and returns the metrics for a status report. It
// returns false when it stored none, as decided by nextServerMetrics.
func (s *statusScopedRequest) updateMetrics(ctx context.Context, serverID uuid.UUID, serverState string, status *pb.ServerStatusEvent) (cache.ServerMetrics, bool, error) {
	prevMetrics, err := s.metricsStore.GetServerMetrics(ctx, serverID.String())
	if err != nil && !errors.Is(err, cache.ErrKeyNotFound) {
		return cache.ServerMetrics{}, false, fmt.Errorf("get previous server metrics: %w", err)
	}

	var prev *cache.ServerMetrics
	if err == nil {
		prev = &prevMetrics
	}

	metrics, ok := nextServerMetrics(prev, serverState, status, time.Now(), s.receivedAt)
	if !ok {
		return cache.ServerMetrics{}, false, nil
	}

	if err := s.metricsStore.SetServerMetrics(ctx, serverID.String(), metrics); err != nil {
		return cache.ServerMetrics{}, false, fmt.Errorf("set server metrics: %w", err)
	}

	return metrics, true, nil
}

// nextServerMetrics returns the metrics to store for a status report, given
// the previously stored metrics (nil if none). A STARTING server has no
// players: the first successful ping makes it AVAILABLE. It returns false
// when a failed ping leaves no player count to store: storing 0 would make
// the server look fresh and empty, so scale-down could stop it while players
// are on it.
func nextServerMetrics(prev *cache.ServerMetrics, serverState string, status *pb.ServerStatusEvent, now, receivedAt time.Time) (cache.ServerMetrics, bool) {
	switch {
	case status.Ping.GetSuccessful():
		pingedPlayerCount := int64(status.Ping.GetPlayerCount())
		metrics := metricsWithPlayerCount(prev, pingedPlayerCount, status, now)
		metrics.PlayerCountReceivedAt = receivedAt
		return metrics, true
	case prev != nil:
		return metricsWithPreviousPlayerCount(*prev, status), true
	case serverState == util.ServerStateStarting:
		return metricsWithPlayerCount(nil, 0, status, now), true
	default:
		return cache.ServerMetrics{}, false
	}
}

// metricsWithPlayerCount moves LastActivity when the player count changed,
// or when no metrics are stored yet.
func metricsWithPlayerCount(prev *cache.ServerMetrics, playerCount int64, status *pb.ServerStatusEvent, now time.Time) cache.ServerMetrics {
	lastActivity := now
	if prev != nil && prev.PlayerCount == playerCount {
		lastActivity = prev.LastActivity
	}

	return cache.ServerMetrics{
		CPUUsage:     status.CpuUsagePercent,
		MemoryUsage:  bytesToMB(status.MemoryUsedBytes),
		LastActivity: lastActivity,
		PlayerCount:  playerCount,
	}
}

// metricsWithPreviousPlayerCount is for a failed ping, which carries no
// player count: it keeps the previous count and LastActivity.
func metricsWithPreviousPlayerCount(prev cache.ServerMetrics, status *pb.ServerStatusEvent) cache.ServerMetrics {
	return cache.ServerMetrics{
		CPUUsage:     status.CpuUsagePercent,
		MemoryUsage:  bytesToMB(status.MemoryUsedBytes),
		LastActivity: prev.LastActivity,
		PlayerCount:  prev.PlayerCount,
	}
}

func (s *statusScopedRequest) recordTelemetry(ctx context.Context, serverID uuid.UUID, snapshot db.GetServerStatusSnapshotByIDAndNetworkRow, metrics cache.ServerMetrics) {
	metadata := s.getOrFetchMetadata(ctx, serverID, snapshot)
	if metadata == nil {
		return
	}

	networkID, _ := uuid.Parse(metadata.NetworkID)

	var groupID *uuid.UUID
	if metadata.ServerGroupID != nil {
		parsed, _ := uuid.Parse(*metadata.ServerGroupID)
		groupID = &parsed
	}

	var persistentServerID *uuid.UUID
	if metadata.PersistentServerID != nil {
		parsed, _ := uuid.Parse(*metadata.PersistentServerID)
		persistentServerID = &parsed
	}

	s.telemetry.RecordServerMetrics(
		ctx, serverID, metadata.ServerName, metadata.ServerType, groupID, metadata.ServerGroupName,
		persistentServerID, metadata.PersistentServerName, networkID, metadata.NetworkName,
		metrics.CPUUsage, metrics.MemoryUsage, metrics.PlayerCount,
	)
}

func (s *statusScopedRequest) getOrFetchMetadata(ctx context.Context, serverID uuid.UUID, snapshot db.GetServerStatusSnapshotByIDAndNetworkRow) *cache.ServerMetadata {
	server := serverFromStatusSnapshot(snapshot)
	return s.metadataLookup(ctx, s.scope, s.metadataStore, serverID, &server)
}

func (s *statusScopedRequest) tryTransitionToAvailable(ctx context.Context, snapshot db.GetServerStatusSnapshotByIDAndNetworkRow, status *pb.ServerStatusEvent) error {
	if status.Ping == nil {
		if event := wideevent.FromContext(ctx); event != nil {
			event.Add(
				zap.String("transition_skip_reason", "ping_nil"),
			)
		}
		return nil
	}
	if !status.Ping.Successful {
		if event := wideevent.FromContext(ctx); event != nil {
			event.Add(
				zap.String("transition_skip_reason", "ping_failed"),
			)
		}
		return nil
	}

	if snapshot.State != util.ServerStateStarting {
		if event := wideevent.FromContext(ctx); event != nil {
			event.Add(
				zap.String("transition_skip_reason", "state_not_transitionable"),
			)
		}
		return nil
	}

	queries := s.scope.Queries()
	server, err := queries.GetServer(ctx, snapshot.ID)
	if err != nil {
		return fmt.Errorf("get server for transition: %w", err)
	}

	oldState := ConvertStateStringToProto(snapshot.State)

	// Fetch configs before changing state to ensure we can publish the event
	configs, err := FetchConfigs(ctx, queries, &server)
	if err != nil {
		return fmt.Errorf("fetch server configs: %w", err)
	}
	if configs == nil {
		if event := wideevent.FromContext(ctx); event != nil {
			event.Add(
				zap.String("transition_skip_reason", "fetch_configs_failed"),
			)
		}
		return nil
	}

	transitioned, err := queries.TransitionServerStartingToAvailable(ctx, snapshot.ID)
	if err != nil {
		return fmt.Errorf("update server state to available: %w", err)
	}
	if !transitioned {
		if event := wideevent.FromContext(ctx); event != nil {
			event.Add(
				zap.String("transition_skip_reason", "state_changed_before_transition"),
			)
		}
		return nil
	}

	_ = s.metadataStore.DeleteServerMetadata(ctx, server.ID.String())

	s.publisher.ServerStateChanged(
		server.McNetworkID.String(), &server,
		configs.Base, configs.Group, configs.Persistent,
		oldState, pb.ServerState_SERVER_STATE_AVAILABLE,
	)
	if event := wideevent.FromContext(ctx); event != nil {
		event.SetStateTransition(snapshot.State, util.ServerStateAvailable)
		event.Add(
			zap.Bool("transitioned", true),
			zap.String("new_server_state", util.ServerStateAvailable),
		)
	}

	return nil
}

func isPreStartingState(state string) bool {
	return state == util.ServerStateQueued || state == util.ServerStatePreparing
}

func sendStatusAck(msg *natsgo.Msg, serverID string, accepted bool, errorMessage string) error {
	ack := &pb.StatusAcknowledgment{
		ServerId:     serverID,
		Accepted:     accepted,
		ErrorMessage: errorMessage,
		Timestamp:    time.Now().Unix(),
	}

	data, err := proto.Marshal(ack)
	if err != nil {
		return fmt.Errorf("marshal status acknowledgment: %w", err)
	}

	if err := msg.Respond(data); err != nil {
		return fmt.Errorf("send status acknowledgment: %w", err)
	}

	return nil
}

func uuidToPgtype(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}

func serverFromStatusSnapshot(snapshot db.GetServerStatusSnapshotByIDAndNetworkRow) db.Server {
	return db.Server{
		ID:                 snapshot.ID,
		McNetworkID:        snapshot.McNetworkID,
		ServerGroupID:      snapshot.ServerGroupID,
		PersistentServerID: snapshot.PersistentServerID,
		ServerhostID:       snapshot.ServerhostID,
		NumericalID:        snapshot.NumericalID,
		State:              snapshot.State,
	}
}

func bytesToMB(bytes int64) float64 {
	if bytes < 0 {
		return 0
	}
	return float64(bytes) / (1024 * 1024)
}

func parseServerStatusSubject(subject string) (networkID string, serverID string, err error) {
	parts := strings.Split(subject, ".")
	if len(parts) != 4 || parts[1] != "server" || parts[3] != "status" || parts[0] == "" || parts[2] == "" {
		return "", "", fmt.Errorf("invalid status subject: %s", subject)
	}

	return parts[0], parts[2], nil
}
