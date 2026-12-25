// Package leader executes controller work reserved for the elected leader.
package leader

import (
	"context"

	"controller-v2/internal/controller"
	"controller-v2/internal/network/assigner"
	"controller-v2/internal/wideevent"

	"go.uber.org/zap"
)

// Tick coordinates one pass of leader-only maintenance work.
type Tick struct {
	assigner               *assigner.ControllerAssigner
	manager                *controller.Manager
	targetedVersionSyncJob MaintenanceJob
	auditRetentionJob      MaintenanceJob
	scheduledRestarts      MaintenanceJob
}

// MaintenanceJob runs only on the leader. RunIfDue reports whether work was due.
type MaintenanceJob interface {
	RunIfDue(ctx context.Context) (bool, error)
}

// NewTick creates a leader maintenance pass with the supplied collaborators.
// Any job may be nil to skip it.
func NewTick(
	assigner *assigner.ControllerAssigner,
	manager *controller.Manager,
	targetedVersionSyncJob MaintenanceJob,
	auditRetentionJob MaintenanceJob,
	scheduledRestarts MaintenanceJob,
) *Tick {
	return &Tick{
		assigner:               assigner,
		manager:                manager,
		targetedVersionSyncJob: targetedVersionSyncJob,
		auditRetentionJob:      auditRetentionJob,
		scheduledRestarts:      scheduledRestarts,
	}
}

// ExecuteTick runs one pass of leader-only maintenance work.
func (l *Tick) ExecuteTick(ctx context.Context) {
	event := wideevent.New("leader_tick")
	event.Operation = "leader_tick"

	var errors []string

	defer func() {
		if len(errors) > 0 {
			event.SetError("leader_tick_errors", errors[0])
			event.Add(zap.Strings("all_errors", errors))
		} else {
			event.SetSuccess()
		}
		wideevent.Emit(event)
	}()
	if recordCancellation(ctx, event, &errors) {
		return
	}

	// Step 1: Unassign inactive networks
	err := l.assigner.UnassignInactiveNetworks(ctx)
	if err != nil {
		errors = append(errors, "unassign_inactive_networks: "+err.Error())
		event.Add(zap.String("unassign_error", err.Error()))
	}
	if recordCancellation(ctx, event, &errors) {
		return
	}

	// Step 2: Cleanup inactive controllers
	err = l.manager.CleanupInactiveControllers(ctx)
	if err != nil {
		errors = append(errors, "cleanup_inactive_controllers: "+err.Error())
		event.Add(zap.String("cleanup_error", err.Error()))
	}
	if recordCancellation(ctx, event, &errors) {
		return
	}

	// Step 3: Assign networks
	err = l.assigner.AssignNetworks(ctx)
	if err != nil {
		errors = append(errors, "assign_networks: "+err.Error())
		event.Add(zap.String("assign_error", err.Error()))
	}
	if recordCancellation(ctx, event, &errors) {
		return
	}

	// Step 4: Sync targeted serverhost version from registry
	if l.targetedVersionSyncJob != nil {
		ran, syncErr := l.targetedVersionSyncJob.RunIfDue(ctx)
		if ran {
			event.Add(zap.Bool("targeted_version_sync_ran", true))
		}
		if syncErr != nil {
			errors = append(errors, "sync_targeted_serverhost_version: "+syncErr.Error())
			event.Add(zap.String("targeted_version_sync_error", syncErr.Error()))
		}
	}
	if recordCancellation(ctx, event, &errors) {
		return
	}

	runMaintenanceJob(ctx, l.auditRetentionJob, "audit_retention", event, &errors)
	if recordCancellation(ctx, event, &errors) {
		return
	}

	runMaintenanceJob(ctx, l.scheduledRestarts, "scheduled_restarts", event, &errors)
	recordCancellation(ctx, event, &errors)
}

func runMaintenanceJob(ctx context.Context, job MaintenanceJob, name string, event *wideevent.WideEvent, errors *[]string) {
	if job == nil {
		return
	}
	ran, err := job.RunIfDue(ctx)
	if ran {
		event.Add(zap.Bool(name+"_ran", true))
	}
	if err != nil {
		*errors = append(*errors, name+": "+err.Error())
		event.Add(zap.String(name+"_error", err.Error()))
	}
}

func recordCancellation(ctx context.Context, event *wideevent.WideEvent, errors *[]string) bool {
	err := ctx.Err()
	if err == nil {
		return false
	}

	message := "leader_tick_context: " + err.Error()
	*errors = append(*errors, message)
	event.Add(zap.String("cancellation_error", err.Error()))
	return true
}
