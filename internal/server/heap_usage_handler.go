package server

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"controller-v2/internal/cache"
	"controller-v2/internal/networkscope"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// HeapUsageHandler stores the Java heap usage that servers report.
type HeapUsageHandler struct {
	scopeFactory networkscope.Factory
	metricsStore cache.MetricsStore
}

// NewHeapUsageHandler creates a handler for server heap usage reports.
func NewHeapUsageHandler(scopeFactory networkscope.Factory, metricsStore cache.MetricsStore) *HeapUsageHandler {
	return &HeapUsageHandler{scopeFactory: scopeFactory, metricsStore: metricsStore}
}

// Handle takes the used heap in bytes as decimal text. It stores a report only
// for a server of the sending network, because the stored key is not scoped by
// network. A report for an unknown server is dropped: a server can still
// report just after it was deleted.
func (h *HeapUsageHandler) Handle(ctx context.Context, networkID, serverID string, heapUsedBytesText []byte) error {
	const bitsThatFitInt64 = 63
	heapUsedBytes, err := strconv.ParseUint(string(heapUsedBytesText), 10, bitsThatFitInt64)
	if err != nil {
		return fmt.Errorf("parse heap used bytes: %w", err)
	}

	scope, err := h.scopeFactory.ForNetwork(networkID)
	if err != nil {
		return fmt.Errorf("scope heap usage report: %w", err)
	}

	serverUUID, err := uuid.Parse(serverID)
	if err != nil {
		return fmt.Errorf("parse server ID: %w", err)
	}

	_, err = scope.Queries().GetServerStatusSnapshot(ctx, uuidToPgtype(serverUUID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get server for heap usage report: %w", err)
	}

	heapUsageMB := bytesToMB(int64(heapUsedBytes))
	if err := h.metricsStore.SetServerHeapUsage(ctx, serverUUID.String(), heapUsageMB); err != nil {
		return fmt.Errorf("set server heap usage: %w", err)
	}
	return nil
}
