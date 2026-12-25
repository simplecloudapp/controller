package web

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
)

// handleStats godoc
// @Summary Get cloud statistics
// @Description Get aggregated statistics for the network including server counts, player stats, resource utilization, and health status
// @Tags stats
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Success 200 {object} models.CloudStats
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID get_stats
// @Router /v0/stats [get]
func (s *HTTPNetworkScopedRequest) handleStats(writer http.ResponseWriter, request *http.Request) {

	dbStats, err := s.queries.GetNetworkStats(request.Context())
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve network statistics")
		return
	}

	activeServerIDs, err := s.queries.GetActiveServerIDs(request.Context())
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve active server IDs")
		return
	}

	serverIDStrings := make([]string, len(activeServerIDs))
	for i, id := range activeServerIDs {
		serverIDStrings[i] = id.String()
	}

	nonProxyServerIDs, err := s.queries.GetActiveNonProxyServerIDs(request.Context())
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve non-proxy server IDs")
		return
	}

	nonProxyServerIDStrings := make([]string, len(nonProxyServerIDs))
	for i, id := range nonProxyServerIDs {
		nonProxyServerIDStrings[i] = id.String()
	}

	metricsSummary, err := loadStatsMetrics(
		request.Context(),
		s.metricsStore,
		serverIDStrings,
		nonProxyServerIDStrings,
		currentTime(s.clock),
	)
	if err != nil {
		respondWithInternalError(writer, err, "Failed to retrieve server metrics")
		return
	}

	stats := mapCloudStats(dbStats, metricsSummary)
	respondWithJSON(writer, http.StatusOK, stats)
}

func loadStatsMetrics(
	ctx context.Context,
	store cache.MetricsStore,
	serverIDs []string,
	nonProxyServerIDs []string,
	now time.Time,
) (statsMetricsSummary, error) {
	metricsByServerID, err := store.GetBulkServerMetrics(ctx, serverIDs)
	if err != nil {
		return statsMetricsSummary{}, fmt.Errorf("get metrics for active servers: %w", err)
	}
	nonProxyMetricsByServerID, err := store.GetBulkServerMetrics(ctx, nonProxyServerIDs)
	if err != nil {
		return statsMetricsSummary{}, fmt.Errorf("get metrics for active non-proxy servers: %w", err)
	}
	return summarizeMetrics(metricsByServerID, nonProxyMetricsByServerID, now), nil
}

type statsMetricsSummary struct {
	totalPlayers   int64
	averageCPU     float64
	totalMemoryUse float64
}

func summarizeMetrics(
	metricsMap map[string]cache.ServerMetrics,
	nonProxyMetricsMap map[string]cache.ServerMetrics,
	now time.Time,
) statsMetricsSummary {
	var totalPlayers int64
	var totalCPU float64
	var totalMemoryUsed float64

	for _, metrics := range nonProxyMetricsMap {
		if !metricsAreFresh(metrics, now) {
			continue
		}
		totalPlayers += metrics.PlayerCount
	}

	freshMetricsCount := 0
	for _, metrics := range metricsMap {
		if !metricsAreFresh(metrics, now) {
			continue
		}
		freshMetricsCount++
		totalCPU += metrics.CPUUsage
		totalMemoryUsed += metrics.MemoryUsage
	}

	var avgCPU float64
	if freshMetricsCount > 0 {
		avgCPU = totalCPU / float64(freshMetricsCount)
	}

	return statsMetricsSummary{
		totalPlayers:   totalPlayers,
		averageCPU:     avgCPU,
		totalMemoryUse: totalMemoryUsed,
	}
}

func mapCloudStats(dbStats db.GetNetworkStatsRow, metrics statsMetricsSummary) models.CloudStats {
	totalMemoryAllocated := toInt64(dbStats.TotalMemoryAllocated)
	totalPlayerCapacity := toInt64(dbStats.TotalPlayerCapacity)
	totalHostMemory := toInt64(dbStats.TotalHostMemory)

	healthyServers := dbStats.ServersAvailable + dbStats.ServersIngame
	playerUtilization := percentage(metrics.totalPlayers, totalPlayerCapacity)
	healthyPercent := percentage(healthyServers, dbStats.ActiveServers)

	return models.CloudStats{
		Servers: models.ServerStats{
			Total:  dbStats.TotalServers,
			Active: dbStats.ActiveServers,
			ByState: models.ServersByState{
				Queued:    dbStats.ServersQueued,
				Preparing: dbStats.ServersPreparing,
				Starting:  dbStats.ServersStarting,
				Available: dbStats.ServersAvailable,
				Ingame:    dbStats.ServersIngame,
				Stopping:  dbStats.ServersStopping,
				Stopped:   dbStats.ServersStopped,
			},
		},
		Players: models.PlayerStats{
			Online:             metrics.totalPlayers,
			Capacity:           totalPlayerCapacity,
			UtilizationPercent: playerUtilization,
		},
		ServerGroups: models.GroupStats{
			Total:  dbStats.TotalGroups,
			Active: dbStats.ActiveGroups,
		},
		PersistentServers: models.PersistentStats{
			Total:  dbStats.TotalPersistent,
			Active: dbStats.ActivePersistent,
		},
		Serverhosts: models.ServerhostStats{
			Total:               dbStats.TotalHosts,
			Active:              dbStats.ActiveHosts,
			TotalMemoryCapacity: totalHostMemory,
		},
		Resources: models.ResourceStats{
			MemoryAllocatedMB: totalMemoryAllocated,
			MemoryUsedMB:      metrics.totalMemoryUse,
			AverageCPUPercent: metrics.averageCPU,
		},
		Health: models.HealthStatus{
			Status:               classifyStatsHealth(dbStats.ActiveServers, healthyPercent),
			HealthyServerPercent: healthyPercent,
		},
	}
}

func percentage(numerator, denominator int64) float64 {
	if denominator <= 0 {
		return 0
	}
	return (float64(numerator) / float64(denominator)) * 100
}

func classifyStatsHealth(activeServers int64, healthyPercent float64) string {
	if activeServers == 0 {
		return "down"
	}
	if healthyPercent < 50 {
		return "degraded"
	}
	return "operational"
}

func toInt64(val interface{}) int64 {
	switch v := val.(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	case int:
		return int64(v)
	case int32:
		return int64(v)
	default:
		return 0
	}
}
