package reconciliation

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"controller-v2/internal/allocation"
	"controller-v2/internal/db"
	"controller-v2/internal/logger"
	"controller-v2/internal/models"
	"controller-v2/internal/network/util"
	planner "controller-v2/internal/reconciler"
	"controller-v2/internal/server"
	"controller-v2/internal/wideevent"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

type reconcileNetworkStats struct {
	succeeded int
	failed    int
}

type networkReconcilePreparation struct {
	reconcileInput         planner.NetworkReconcileInput
	groupPreparationErrors []groupPreparationError
}

type groupPreparationError struct {
	group db.ServerGroup
	err   error
}

type networkServerStartResult struct {
	allocationResult       *allocation.Result
	newlyRegisteredServers []*db.Server
	requests               []server.StartRequestAndHost
	requestStats           startRequestStats
	startRequestInfos      []StartRequestInfo
}

func (r *Executor) reconcileNetworks(ctx context.Context, networks []db.McNetwork, data *NetworkData) reconcileNetworkStats {
	var wg sync.WaitGroup
	var mu sync.Mutex
	stats := reconcileNetworkStats{}

	wg.Add(len(networks))
	for _, network := range networks {
		go func(net db.McNetwork) {
			defer wg.Done()

			networkInfo, err := r.createNetworkInfo(ctx, net, data)
			if err != nil {
				event := wideevent.New("reconciler_network")
				event.Operation = reconcileNetworkOperation
				event.NetworkID = net.ID.String()
				event.Add(zap.String("network_name", net.Name))
				event.SetError("create_network_info_failed", err.Error())
				wideevent.Emit(event)

				mu.Lock()
				stats.failed++
				mu.Unlock()
				return
			}

			if err := r.reconcileNetwork(ctx, networkInfo); err != nil {
				mu.Lock()
				stats.failed++
				mu.Unlock()
				return
			}

			mu.Lock()
			stats.succeeded++
			mu.Unlock()
		}(network)
	}

	wg.Wait()
	return stats
}

func (r *Executor) reconcileNetwork(ctx context.Context, networkInfo *util.NetworkInfo) error {
	network := networkInfo.GetNetwork()
	networkUUID := uuid.UUID(network.ID.Bytes)
	reconcileCtx, span := r.telemetry.StartNetworkReconciliationSpan(ctx, networkUUID, network.Name)
	defer span.End()

	reconcileEvent := newNetworkReconcileEvent(network)
	reconcileCtx = wideevent.WithEvent(reconcileCtx, reconcileEvent)

	var eventErrType string
	var eventErr error
	defer func() {
		finishNetworkReconcileEvent(reconcileEvent, eventErrType, eventErr)
	}()

	deletedCount, err := r.deleteInactiveServers(reconcileCtx, networkInfo)
	if err != nil {
		reconcileEvent.Add(zap.Int("deleted_inactive_servers", deletedCount))
		eventErrType, eventErr = "delete_inactive_servers_failed", err
		return err
	}

	deletedStuckCount, err := r.deleteStuckServers(reconcileCtx, networkInfo)
	reconcileEvent.Add(zap.Int("deleted_stuck_servers", deletedStuckCount))
	if err != nil {
		eventErrType, eventErr = "delete_stuck_servers_failed", err
		return err
	}
	if deletedStuckCount > 0 {
		// The plan would still count the deleted servers and send starts for
		// the deleted QUEUED ones; the next tick plans without them.
		reconcileEvent.Add(
			zap.Int("deleted_inactive_servers", deletedCount),
			zap.Bool("is_noop", false),
		)
		return nil
	}

	completedRestarts, err := r.completeRollingRestarts(reconcileCtx, networkInfo)
	reconcileEvent.Add(zap.Int("completed_rolling_restarts", completedRestarts))
	if err != nil {
		eventErrType, eventErr = "complete_rolling_restarts_failed", err
		return err
	}

	plan, report := buildNetworkReconcilePlan(networkInfo)
	r.recordNetworkReconciliationSummary(reconcileCtx, networkInfo, report)
	now := time.Now()
	plan, manualStartResult := applyManualStarts(networkInfo, plan, now)

	startResult, errType, err := r.prepareNetworkServerStarts(reconcileCtx, networkInfo, plan, manualStartResult, now)
	if err != nil {
		eventErrType, eventErr = errType, err
		return err
	}

	r.recordDetails(reconcileEvent, networkInfo, deletedCount, completedRestarts, plan, startResult)
	if err := r.communicateChanges(reconcileCtx, networkInfo, plan.ServersToStop, startResult.requests); err != nil {
		eventErrType, eventErr = "communicate_changes_failed", err
		return err
	}
	r.recordMetrics(reconcileCtx, networkInfo)

	return nil
}

func (r *Executor) prepareNetworkServerStarts(
	ctx context.Context,
	networkInfo *util.NetworkInfo,
	plan planner.ReconcilePlan,
	manualStartResult ManualStartResult,
	now time.Time,
) (networkServerStartResult, string, error) {
	allocations, allocationResult := r.allocateServers(networkInfo, plan.ServersToStart)
	newlyRegisteredServers, registerErr := r.registerServers(ctx, networkInfo, allocations)
	outcomes := decideManualStartOutcomes(manualStartTick{
		accepted:        manualStartResult.Accepted,
		allocations:     allocations,
		registeredCount: len(newlyRegisteredServers),
		activeHostIDs:   activeHostIDs(allocationResult),
		queuedAt:        manualStartQueueTimes(networkInfo.GetManualServerStarts()),
		now:             now,
	})
	failures := slices.Concat(manualStartResult.Failures, outcomes.failures)
	result := networkServerStartResult{
		allocationResult:       allocationResult,
		newlyRegisteredServers: newlyRegisteredServers,
	}
	if errType, err := r.finalizeManualStarts(ctx, failures, outcomes.fulfilledIDs, registerErr); err != nil {
		return result, errType, err
	}

	serversToStart := networkInfo.GetServersByState(util.ServerStateQueued)
	serversToStart = append(serversToStart, newlyRegisteredServers...)
	result.requests, result.requestStats, result.startRequestInfos = r.createStartRequests(
		networkInfo,
		serversToStart,
		buildRegisteredServerSet(newlyRegisteredServers),
	)
	return result, "", nil
}

func applyManualStarts(networkInfo *util.NetworkInfo, plan planner.ReconcilePlan, now time.Time) (planner.ReconcilePlan, ManualStartResult) {
	manualStartResult := ProcessManualStarts(networkInfo, plan.ServersToStart, now)
	plan.ServersToStart = append(plan.ServersToStart, manualStartResult.Accepted...)
	return plan, manualStartResult
}

// finalizeManualStarts deletes the fulfilled manual starts and stores the failed ones, also after
// a registration error, since the servers registered before it start anyway.
func (r *Executor) finalizeManualStarts(
	ctx context.Context,
	failures []ManualStartFailure,
	fulfilledIDs []pgtype.UUID,
	registerErr error,
) (string, error) {
	resolveErr := ResolveManualStarts(ctx, r.database.ManualStartResolver, failures, fulfilledIDs)
	switch {
	case registerErr != nil && resolveErr != nil:
		return "register_servers_and_resolve_manual_starts_failed", resolveErr
	case registerErr != nil:
		return "register_servers_failed", registerErr
	case resolveErr != nil:
		return "resolve_manual_starts_failed", resolveErr
	default:
		return "", nil
	}
}

func newNetworkReconcileEvent(network db.McNetwork) *wideevent.WideEvent {
	event := wideevent.New("reconciler_network")
	event.Operation = reconcileNetworkOperation
	event.NetworkID = network.ID.String()
	event.Add(zap.String("network_name", network.Name))
	return event
}

func finishNetworkReconcileEvent(event *wideevent.WideEvent, errType string, err error) {
	if err != nil {
		event.SetError(errType, err.Error())
	} else {
		event.SetSuccess()
	}
	wideevent.Emit(event)
}

func buildNetworkReconcilePlan(
	networkInfo *util.NetworkInfo,
) (planner.ReconcilePlan, NetworkReconcileReport) {
	preparation := prepareNetworkReconcileInput(networkInfo)
	plan := planner.NewNetworkReconciler(preparation.reconcileInput).Reconcile()
	report := buildNetworkReconcileReport(preparation, len(networkInfo.GetPersistentServers()))
	return plan, report
}

func (r *Executor) recordDetails(
	event *wideevent.WideEvent,
	networkInfo *util.NetworkInfo,
	deletedCount int,
	completedRestarts int,
	plan planner.ReconcilePlan,
	startResult networkServerStartResult,
) {
	isNoop := completedRestarts == 0 && isNoopReconciliation(
		deletedCount,
		&plan,
		len(startResult.newlyRegisteredServers),
		len(startResult.requests),
		startResult.requestStats,
	)
	event.Add(zap.Bool("is_noop", isNoop))
	if isNoop {
		return
	}
	r.addNonNoopReconcileEventDetails(
		event,
		networkInfo,
		deletedCount,
		plan,
		startResult.allocationResult,
		startResult.newlyRegisteredServers,
		startResult.requests,
		startResult.requestStats,
		startResult.startRequestInfos,
	)
}

func (r *Executor) communicateChanges(
	ctx context.Context,
	networkInfo *util.NetworkInfo,
	serversToStop []string,
	requests []server.StartRequestAndHost,
) error {
	scope, err := r.scopeFactory.ForNetworkUUID(networkInfo.GetNetwork().ID)
	if err != nil {
		return fmt.Errorf("network scope: %w", err)
	}
	r.serverHostCommunicator.CommunicateChanges(ctx, scope, serversToStop, requests)
	return nil
}

func (r *Executor) recordMetrics(
	ctx context.Context,
	networkInfo *util.NetworkInfo,
) {
	network := networkInfo.GetNetwork()
	r.telemetry.RecordNetworkMetrics(
		ctx,
		uuid.UUID(network.ID.Bytes),
		network.Name,
		len(networkInfo.GetGroups()),
		len(networkInfo.GetServersWithMetrics()),
		len(networkInfo.GetBlueprints()),
	)
}

func (r *Executor) addNonNoopReconcileEventDetails(
	reconcileEvent *wideevent.WideEvent,
	networkInfo *util.NetworkInfo,
	deletedCount int,
	plan planner.ReconcilePlan,
	allocationResult *allocation.Result,
	newlyRegisteredServers []*db.Server,
	requests []server.StartRequestAndHost,
	requestStats startRequestStats,
	startRequestInfos []StartRequestInfo,
) {
	decisionsWithAction := filterGroupDecisionsWithAction(plan.GroupDecisions)
	registeredInfos := r.buildRegisteredServerInfos(networkInfo, newlyRegisteredServers)

	reconcileEvent.Add(
		zap.Int("deleted_inactive_servers", deletedCount),
		zap.Int("servers_to_start", len(plan.ServersToStart)),
		zap.Int("servers_to_stop", len(plan.ServersToStop)),
		zap.Int("group_decision_count", len(decisionsWithAction)),
		zap.Int("persistent_decision_count", len(plan.PersistentDecisions)),
	)
	if len(decisionsWithAction) > 0 {
		reconcileEvent.Add(zap.Array("group_decisions", planner.GroupDecisionArray(decisionsWithAction)))
	}
	if len(plan.PersistentDecisions) > 0 {
		reconcileEvent.Add(zap.Array("persistent_decisions", planner.PersistentDecisionArray(plan.PersistentDecisions)))
	}
	reconcileEvent.Add(zap.Object("allocation_result", allocationResult))
	if len(allocationResult.Decisions) > 0 {
		reconcileEvent.Add(zap.Array("allocation_decisions", allocation.DecisionArray(allocationResult.Decisions)))
	}
	reconcileEvent.Add(
		zap.Int("registered_servers_count", len(newlyRegisteredServers)),
		zap.Int("start_requests_count", len(requests)),
		zap.Int("start_request_errors", requestStats.startRequestErrors),
		zap.Int("start_request_missing_host", requestStats.missingHost),
		zap.Int("start_request_missing_group", requestStats.missingGroup),
		zap.Int("start_request_missing_persistent", requestStats.missingPersistentServer),
	)
	if len(registeredInfos) > 0 {
		reconcileEvent.Add(zap.Array("registered_servers", RegisteredServerInfoArray(registeredInfos)))
	}
	if len(startRequestInfos) > 0 {
		reconcileEvent.Add(zap.Array("start_requests", StartRequestInfoArray(startRequestInfos)))
	}
}

func prepareNetworkReconcileInput(
	networkInfo *util.NetworkInfo,
) networkReconcilePreparation {
	restartsByGroup := make(map[pgtype.UUID]*db.RollingRestart)
	for _, restart := range networkInfo.GetRollingRestarts() {
		if restart.McNetworkID == networkInfo.GetNetwork().ID {
			restartsByGroup[restart.ServerGroupID] = &restart
		}
	}
	groups := networkInfo.GetGroups()
	preparedGroups := make([]planner.PreparedGroupReconcileInput, 0, len(groups))
	groupPreparationErrors := make([]groupPreparationError, 0)

	for _, group := range groups {
		var scalingConfig models.ScalingConfig
		if err := json.Unmarshal(group.ScalingConfig, &scalingConfig); err != nil {
			groupPreparationErrors = append(groupPreparationErrors, groupPreparationError{
				group: group,
				err:   fmt.Errorf("parse scaling config for group %s: %w", group.ID.String(), err),
			})
			continue
		}

		reconcileScalingConfig, err := planner.NewReconcileScalingConfig(scalingConfig)
		if err != nil {
			groupPreparationErrors = append(groupPreparationErrors, groupPreparationError{
				group: group,
				err:   fmt.Errorf("validate scaling config for group %s: %w", group.ID.String(), err),
			})
			continue
		}

		groupInput := planner.PreparedGroupReconcileInput{
			Group:           group,
			ScalingConfig:   reconcileScalingConfig,
			HostPreferences: buildHostPreferences(networkInfo.GetHosts(), group.DeploymentConfig),
		}

		groupInput.RollingRestart = restartsByGroup[group.ID]

		preparedGroups = append(preparedGroups, groupInput)
	}

	return networkReconcilePreparation{
		reconcileInput: planner.NetworkReconcileInput{
			NetworkInfo: networkInfo,
			Groups:      preparedGroups,
		},
		groupPreparationErrors: groupPreparationErrors,
	}
}

func (r *Executor) deleteInactiveServers(ctx context.Context, info *util.NetworkInfo) (int, error) {
	deletedCount, err := r.serverDeleter.DeleteInactiveServers(ctx, info.GetServersWithMetrics())
	if err != nil {
		return deletedCount, fmt.Errorf("failed to delete inactive servers: %w", err)
	}
	return deletedCount, nil
}

const failedManualStartTTL = 1 * time.Hour

func (r *Executor) cleanupFailedManualStarts(ctx context.Context) {
	cutoff := time.Now().Add(-failedManualStartTTL)
	if err := r.database.FailedManualStartCleaner.CleanupFailedManualServerStarts(ctx, dbCleanupCutoff(cutoff)); err != nil {
		if logger.ShouldLog("cleanup_failed_manual_starts") {
			logger.WithRateLimit("cleanup_failed_manual_starts").Warn(
				"Failed to cleanup failed manual server starts",
				zap.Error(err),
			)
		}
	}
}
