package reconciliation

import (
	"context"
	"controller-v2/internal/cache"
	"controller-v2/internal/communicator"
	"controller-v2/internal/logger"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/server"
	"controller-v2/internal/telemetry"
	"controller-v2/internal/wideevent"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

// Executor applies reconciliation plans for the networks assigned to a controller.
type Executor struct {
	currentControllerID    string
	serverHostCommunicator communicator.ServerHostCommunicator
	database               DatabaseDependencies
	scopeFactory           networkscope.Factory
	metricsStore           cache.MetricsStore
	telemetry              telemetry.Telemetry
	serverDeleter          *server.Deleter
}

const reconcileNetworkOperation = "reconcile_network"

// NewExecutor creates an executor with the dependencies required to reconcile assigned networks.
func NewExecutor(
	currentControllerID string,
	serverHostCommunicator communicator.ServerHostCommunicator,
	database DatabaseDependencies,
	scopeFactory networkscope.Factory,
	store cache.MetricsStore,
	telemetry telemetry.Telemetry,
	serverDeleter *server.Deleter,
) *Executor {
	return &Executor{
		currentControllerID:    currentControllerID,
		serverHostCommunicator: serverHostCommunicator,
		database:               database,
		scopeFactory:           scopeFactory,
		metricsStore:           store,
		telemetry:              telemetry,
		serverDeleter:          serverDeleter,
	}
}

// Execute runs one reconciliation tick for the networks assigned to this controller.
func (r *Executor) Execute(ctx context.Context) {
	startTime := time.Now()
	tickEvent := wideevent.New("reconciler_tick")
	tickEvent.Operation = "reconcile_tick"
	var tickErr error
	var tickErrType string
	defer func() {
		if tickErr != nil {
			tickEvent.SetError(tickErrType, tickErr.Error())
		} else {
			tickEvent.SetSuccess()
		}
		wideevent.Emit(tickEvent)
	}()

	fetchStart := time.Now()
	networks, err := r.database.ControllerNetworks.GetNetworksForController(
		ctx,
		pgtype.Text{String: r.currentControllerID, Valid: true},
	)
	if err != nil {
		tickErr = err
		tickErrType = "fetch_networks_failed"
		return
	}
	tickEvent.Add(zap.Int("network_count", len(networks)))

	if len(networks) == 0 {
		tickEvent.Add(
			zap.Int64("db_fetch_duration_ms", time.Since(fetchStart).Milliseconds()),
			zap.Int("networks_succeeded", 0),
			zap.Int("networks_failed", 0),
		)
		return
	}

	r.cleanupFailedManualStarts(ctx)

	networkData, err := r.fetchAllNetworkData(ctx, networks)
	tickEvent.Add(zap.Int64("db_fetch_duration_ms", time.Since(fetchStart).Milliseconds()))
	if err != nil {
		tickErr = fmt.Errorf("failed to fetch network data: %w", err)
		tickErrType = "fetch_network_data_failed"
		duration := time.Since(startTime)
		r.telemetry.RecordReconcilerExecution(ctx, duration, false, 0, 0, 0)
		return
	}

	reconcileStats := r.reconcileNetworks(ctx, networks, networkData)
	duration := time.Since(startTime)

	tickEvent.Add(
		zap.Int("networks_reconciled", len(networks)),
		zap.Int("networks_succeeded", reconcileStats.succeeded),
		zap.Int("networks_failed", reconcileStats.failed),
		zap.Int("groups_reconciled", len(networkData.ServerGroups)),
		zap.Int("persistent_servers_reconciled", len(networkData.PersistentServers)),
		zap.Int("servers_reconciled", len(networkData.Servers)),
	)

	if reconcileStats.failed > 0 && logger.ShouldLog("reconciler_network_failures") {
		logger.WithRateLimit("reconciler_network_failures").Warn(
			"Reconciler tick completed with failed networks",
			zap.Int("networks_failed", reconcileStats.failed),
			zap.Int("networks_succeeded", reconcileStats.succeeded),
			zap.Int("network_count", len(networks)),
		)
	}

	r.telemetry.RecordReconcilerExecution(ctx, duration, true, len(networks), len(networkData.ServerGroups), len(networkData.Servers))
}
