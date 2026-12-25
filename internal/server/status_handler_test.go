package server

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/telemetry"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/google/uuid"
)

func TestUpdateMetricsKeepsPlayerCountWhenPingFails(t *testing.T) {
	ctx := context.Background()
	store := newTestMetricsStore(t)
	request := statusScopedRequest{metricsStore: store}
	serverID := uuid.New()
	lastActivity := time.Date(2026, time.November, 1, 12, 0, 0, 0, time.UTC)
	const knownPlayerCount = 7
	if err := store.SetServerMetrics(ctx, serverID.String(), cache.ServerMetrics{
		PlayerCount:  knownPlayerCount,
		LastActivity: lastActivity,
	}); err != nil {
		t.Fatalf("seed metrics: %v", err)
	}
	const cpuPercent = 42.0
	const memoryMB = 512.0
	const memoryBytes = memoryMB * 1024 * 1024

	_, _, err := request.updateMetrics(ctx, serverID, util.ServerStateAvailable, &pb.ServerStatusEvent{
		ServerId:        serverID.String(),
		CpuUsagePercent: cpuPercent,
		MemoryUsedBytes: memoryBytes,
		Ping:            &pb.PingStatus{Successful: false},
	})
	if err != nil {
		t.Fatalf("updateMetrics() error = %v", err)
	}

	got, err := store.GetServerMetrics(ctx, serverID.String())
	if err != nil {
		t.Fatalf("get metrics: %v", err)
	}
	if got.PlayerCount != knownPlayerCount {
		t.Errorf("PlayerCount = %d, want the last known %d", got.PlayerCount, knownPlayerCount)
	}
	if !got.LastActivity.Equal(lastActivity) {
		t.Errorf("LastActivity = %v, want unchanged %v", got.LastActivity, lastActivity)
	}
	if got.CPUUsage != cpuPercent || got.MemoryUsage != memoryMB {
		t.Errorf("CPU/memory = %v/%v, want %v/%v from the failed-ping status", got.CPUUsage, got.MemoryUsage, cpuPercent, memoryMB)
	}
}

func TestUpdateMetricsStoresNothingWhenFirstPingOfAvailableServerFails(t *testing.T) {
	ctx := context.Background()
	store := newTestMetricsStore(t)
	request := statusScopedRequest{metricsStore: store}
	serverID := uuid.New()

	failedPings := []*pb.PingStatus{nil, {Successful: false}}
	for _, ping := range failedPings {
		_, _, err := request.updateMetrics(ctx, serverID, util.ServerStateAvailable, &pb.ServerStatusEvent{
			ServerId:        serverID.String(),
			CpuUsagePercent: 42,
			Ping:            ping,
		})
		if err != nil {
			t.Fatalf("updateMetrics() error = %v", err)
		}
	}

	// Without a known player count, storing 0 would make the server look
	// fresh and empty, so scale-down could pick it.
	if _, err := store.GetServerMetrics(ctx, serverID.String()); !errors.Is(err, cache.ErrKeyNotFound) {
		t.Fatalf("GetServerMetrics() error = %v, want ErrKeyNotFound", err)
	}
}

func TestUpdateMetricsStoresPlayerCountFromSuccessfulPing(t *testing.T) {
	ctx := context.Background()
	store := newTestMetricsStore(t)
	receivedAt := time.Now().Add(-time.Minute)
	request := statusScopedRequest{metricsStore: store, receivedAt: receivedAt}
	serverID := uuid.New()
	lastActivity := time.Date(2026, time.November, 1, 12, 0, 0, 0, time.UTC)
	if err := store.SetServerMetrics(ctx, serverID.String(), cache.ServerMetrics{
		PlayerCount:  7,
		LastActivity: lastActivity,
	}); err != nil {
		t.Fatalf("seed metrics: %v", err)
	}
	const pingedPlayerCount = 0

	_, _, err := request.updateMetrics(ctx, serverID, util.ServerStateAvailable, &pb.ServerStatusEvent{
		ServerId: serverID.String(),
		Ping:     &pb.PingStatus{Successful: true, PlayerCount: pingedPlayerCount},
	})
	if err != nil {
		t.Fatalf("updateMetrics() error = %v", err)
	}

	got, err := store.GetServerMetrics(ctx, serverID.String())
	if err != nil {
		t.Fatalf("get metrics: %v", err)
	}
	if got.PlayerCount != pingedPlayerCount {
		t.Errorf("PlayerCount = %d, want %d from the successful ping", got.PlayerCount, pingedPlayerCount)
	}
	if !got.LastActivity.After(lastActivity) {
		t.Errorf("LastActivity = %v, want it moved past %v", got.LastActivity, lastActivity)
	}
	if !got.PlayerCountReceivedAt.Equal(receivedAt) {
		t.Errorf("PlayerCountReceivedAt = %v, want receipt time %v", got.PlayerCountReceivedAt, receivedAt)
	}
}

func TestUpdateMetricsForgetsPlayerCountObservationWhenPingFails(t *testing.T) {
	ctx := context.Background()
	store := newTestMetricsStore(t)
	request := statusScopedRequest{metricsStore: store, receivedAt: time.Now()}
	serverID := uuid.New()
	if err := store.SetServerMetrics(ctx, serverID.String(), cache.ServerMetrics{
		PlayerCount:           0,
		PlayerCountReceivedAt: time.Now(),
	}); err != nil {
		t.Fatalf("seed metrics: %v", err)
	}

	_, _, err := request.updateMetrics(ctx, serverID, util.ServerStateAvailable, &pb.ServerStatusEvent{
		ServerId: serverID.String(),
		Ping:     &pb.PingStatus{Successful: false},
	})
	if err != nil {
		t.Fatalf("updateMetrics() error = %v", err)
	}

	got, err := store.GetServerMetrics(ctx, serverID.String())
	if err != nil {
		t.Fatalf("get metrics: %v", err)
	}
	if !got.PlayerCountReceivedAt.IsZero() {
		t.Errorf("PlayerCountReceivedAt = %v, want zero after a failed ping", got.PlayerCountReceivedAt)
	}
}

func TestUpdateMetricsKeepsLastActivityWhenPlayerCountIsUnchanged(t *testing.T) {
	ctx := context.Background()
	store := newTestMetricsStore(t)
	request := statusScopedRequest{metricsStore: store}
	serverID := uuid.New()
	lastActivity := time.Date(2026, time.November, 1, 12, 0, 0, 0, time.UTC)
	const playerCount = 7
	if err := store.SetServerMetrics(ctx, serverID.String(), cache.ServerMetrics{
		PlayerCount:  playerCount,
		LastActivity: lastActivity,
	}); err != nil {
		t.Fatalf("seed metrics: %v", err)
	}

	_, _, err := request.updateMetrics(ctx, serverID, util.ServerStateAvailable, &pb.ServerStatusEvent{
		ServerId: serverID.String(),
		Ping:     &pb.PingStatus{Successful: true, PlayerCount: playerCount},
	})
	if err != nil {
		t.Fatalf("updateMetrics() error = %v", err)
	}

	got, err := store.GetServerMetrics(ctx, serverID.String())
	if err != nil {
		t.Fatalf("get metrics: %v", err)
	}
	if !got.LastActivity.Equal(lastActivity) {
		t.Errorf("LastActivity = %v, want unchanged %v", got.LastActivity, lastActivity)
	}
}

func TestUpdateMetricsStoresStartingServerWithoutPlayers(t *testing.T) {
	ctx := context.Background()
	store := newTestMetricsStore(t)
	request := statusScopedRequest{metricsStore: store, receivedAt: time.Now()}
	serverID := uuid.New()
	const cpuPercent = 42.0

	_, _, err := request.updateMetrics(ctx, serverID, util.ServerStateStarting, &pb.ServerStatusEvent{
		ServerId:        serverID.String(),
		CpuUsagePercent: cpuPercent,
		Ping:            &pb.PingStatus{Successful: false},
	})
	if err != nil {
		t.Fatalf("updateMetrics() error = %v", err)
	}

	got, err := store.GetServerMetrics(ctx, serverID.String())
	if err != nil {
		t.Fatalf("get metrics: %v", err)
	}
	if got.PlayerCount != 0 {
		t.Errorf("PlayerCount = %d, want 0 for a starting server", got.PlayerCount)
	}
	if !got.PlayerCountReceivedAt.IsZero() {
		t.Errorf("PlayerCountReceivedAt = %v, want zero for an assumed player count", got.PlayerCountReceivedAt)
	}
	if got.CPUUsage != cpuPercent {
		t.Errorf("CPUUsage = %v, want %v", got.CPUUsage, cpuPercent)
	}
}

func TestProcessRecordsKeptPlayerCountInTelemetryWhenPingFails(t *testing.T) {
	ctx := context.Background()
	store := newTestMetricsStore(t)
	recorder := &playerCountRecorder{}
	request := statusScopedRequest{
		metricsStore:   store,
		telemetry:      recorder,
		metadataLookup: lookupTestServerMetadata,
	}
	serverID := uuid.New()
	const knownPlayerCount = 7
	if err := store.SetServerMetrics(ctx, serverID.String(), cache.ServerMetrics{PlayerCount: knownPlayerCount}); err != nil {
		t.Fatalf("seed metrics: %v", err)
	}
	snapshot := db.GetServerStatusSnapshotByIDAndNetworkRow{State: util.ServerStateAvailable}

	err := request.process(ctx, serverID, snapshot, &pb.ServerStatusEvent{
		ServerId: serverID.String(),
		Ping:     &pb.PingStatus{Successful: false},
	})
	if err != nil {
		t.Fatalf("process() error = %v", err)
	}

	want := []int64{knownPlayerCount}
	if !slices.Equal(recorder.playerCounts, want) {
		t.Fatalf("recorded player counts = %v, want %v", recorder.playerCounts, want)
	}
}

func TestProcessRecordsNoTelemetryWhenFirstPingOfAvailableServerFails(t *testing.T) {
	ctx := context.Background()
	recorder := &playerCountRecorder{}
	request := statusScopedRequest{
		metricsStore:   newTestMetricsStore(t),
		telemetry:      recorder,
		metadataLookup: lookupTestServerMetadata,
	}
	serverID := uuid.New()
	snapshot := db.GetServerStatusSnapshotByIDAndNetworkRow{State: util.ServerStateAvailable}

	err := request.process(ctx, serverID, snapshot, &pb.ServerStatusEvent{
		ServerId: serverID.String(),
		Ping:     &pb.PingStatus{Successful: false},
	})
	if err != nil {
		t.Fatalf("process() error = %v", err)
	}

	if len(recorder.playerCounts) != 0 {
		t.Fatalf("recorded player counts = %v, want none without a known count", recorder.playerCounts)
	}
}

// playerCountRecorder records the player count of each RecordServerMetrics
// call. Calling any other Telemetry method panics.
type playerCountRecorder struct {
	telemetry.Telemetry
	playerCounts []int64
}

func (r *playerCountRecorder) RecordServerMetrics(_ context.Context, _ uuid.UUID, _ string, _ string, _ *uuid.UUID, _ string, _ *uuid.UUID, _ string, _ uuid.UUID, _ string, _ float64, _ float64, playerCount int64) {
	r.playerCounts = append(r.playerCounts, playerCount)
}

func lookupTestServerMetadata(_ context.Context, _ networkscope.NetworkScope, _ cache.MetadataStore, serverID uuid.UUID, _ *db.Server) *cache.ServerMetadata {
	return &cache.ServerMetadata{ServerID: serverID.String(), NetworkID: uuid.NewString()}
}

func newTestMetricsStore(t *testing.T) cache.MetricsStore {
	t.Helper()
	store := cache.NewMetricsStore(cache.NewMemoryStore(time.Hour, 0), 0)
	t.Cleanup(func() { _ = store.Close() })
	return store
}
