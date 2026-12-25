package reconciliation

import (
	"context"
	"controller-v2/internal/db"
	"controller-v2/internal/network/util"
	planner "controller-v2/internal/reconciler"
	"controller-v2/internal/wideevent"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// GroupReconcileReport summarizes preparation and reconciliation for one server group.
type GroupReconcileReport struct {
	Group       db.ServerGroup
	ScalingMode string
	Error       error
}

// NetworkReconcileReport summarizes the groups and persistent servers considered for a network.
type NetworkReconcileReport struct {
	Groups                []GroupReconcileReport
	PersistentServerCount int
}

const maxReconcileErrorDetails = 25

type groupMetricsSummary struct {
	totalServers int
	totalPlayers int64
	avgCPU       float64
	avgMemory    float64
}

func buildGroupPreparationErrorReports(groupPreparationErrors []groupPreparationError) []GroupReconcileReport {
	reports := make([]GroupReconcileReport, 0, len(groupPreparationErrors))
	for _, groupPreparationError := range groupPreparationErrors {
		reports = append(reports, GroupReconcileReport{
			Group: groupPreparationError.group,
			Error: groupPreparationError.err,
		})
	}
	return reports
}

func buildPreparedGroupReports(groupInputs []planner.PreparedGroupReconcileInput) []GroupReconcileReport {
	reports := make([]GroupReconcileReport, 0, len(groupInputs))
	for _, groupInput := range groupInputs {
		reports = append(reports, GroupReconcileReport{
			Group:       groupInput.Group,
			ScalingMode: groupInput.ScalingConfig.Mode.String(),
		})
	}
	return reports
}

func buildNetworkReconcileReport(
	preparation networkReconcilePreparation,
	persistentServerCount int,
) NetworkReconcileReport {
	groupReports := buildPreparedGroupReports(preparation.reconcileInput.Groups)
	additionalGroupReports := buildGroupPreparationErrorReports(preparation.groupPreparationErrors)
	mergedGroupReports := make([]GroupReconcileReport, 0, len(groupReports)+len(additionalGroupReports))
	mergedGroupReports = append(mergedGroupReports, groupReports...)
	mergedGroupReports = append(mergedGroupReports, additionalGroupReports...)

	return NetworkReconcileReport{
		Groups:                mergedGroupReports,
		PersistentServerCount: persistentServerCount,
	}
}

func (r *Executor) recordNetworkReconciliationSummary(
	ctx context.Context,
	networkInfo *util.NetworkInfo,
	report NetworkReconcileReport,
) {
	if event := wideevent.FromContext(ctx); event != nil {
		groupErrors := buildGroupReconcileErrorDetails(report.Groups, maxReconcileErrorDetails)

		event.Add(
			zap.Int("group_count", len(report.Groups)),
			zap.Int("group_reconcile_errors", countGroupReconcileErrors(report.Groups)),
			zap.Int("persistent_server_count", report.PersistentServerCount),
		)
		if len(groupErrors) > 0 {
			event.Add(
				zap.Int("group_error_details_capped", maxReconcileErrorDetails),
				zap.Any("group_reconcile_error_details", groupErrors),
			)
		}
	}

	network := networkInfo.GetNetwork()
	networkUUID := uuid.UUID(network.ID.Bytes)
	for _, groupReport := range report.Groups {
		if groupReport.Error != nil {
			continue
		}

		groupMetrics := buildGroupMetricsSummary(networkInfo.GetServersWithMetricsByGroup(groupReport.Group.ID))
		groupUUID := uuid.UUID(groupReport.Group.ID.Bytes)
		r.telemetry.RecordGroupMetrics(
			ctx,
			groupUUID,
			networkUUID,
			groupReport.Group.Name,
			network.Name,
			groupReport.ScalingMode,
			groupMetrics.totalServers,
			groupMetrics.totalPlayers,
			groupMetrics.avgCPU,
			groupMetrics.avgMemory,
		)
	}
}

func buildGroupMetricsSummary(servers []util.ServerWithMetrics) groupMetricsSummary {
	totalServers := len(servers)
	var totalPlayers int64
	var totalCPU, totalMemory float64
	serverCount := 0

	for _, srv := range servers {
		if !srv.MetricsFresh || srv.Metrics.PlayerCount <= 0 {
			continue
		}
		totalPlayers += srv.Metrics.PlayerCount
		totalCPU += srv.Metrics.CPUUsage
		totalMemory += srv.Metrics.MemoryUsage
		serverCount++
	}

	var avgCPU, avgMemory float64
	if serverCount > 0 {
		avgCPU = totalCPU / float64(serverCount)
		avgMemory = totalMemory / float64(serverCount)
	}

	return groupMetricsSummary{
		totalServers: totalServers,
		totalPlayers: totalPlayers,
		avgCPU:       avgCPU,
		avgMemory:    avgMemory,
	}
}

func countGroupReconcileErrors(groups []GroupReconcileReport) int {
	count := 0
	for _, group := range groups {
		if group.Error != nil {
			count++
		}
	}
	return count
}

func buildGroupReconcileErrorDetails(groups []GroupReconcileReport, limit int) []map[string]string {
	details := make([]map[string]string, 0, min(limit, len(groups)))
	for _, group := range groups {
		if group.Error == nil {
			continue
		}
		if len(details) >= limit {
			break
		}
		details = append(details, map[string]string{
			"group_id":   group.Group.ID.String(),
			"group_name": group.Group.Name,
			"error":      group.Error.Error(),
		})
	}
	return details
}
