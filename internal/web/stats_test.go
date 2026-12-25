package web

import (
	"reflect"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
	"controller-v2/internal/models"
)

func TestSummarizeMetrics(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name            string
		metrics         map[string]cache.ServerMetrics
		nonProxyMetrics map[string]cache.ServerMetrics
		want            statsMetricsSummary
	}{
		{
			name: "empty metrics",
		},
		{
			name: "players exclude proxies and resources include all servers",
			metrics: map[string]cache.ServerMetrics{
				"proxy":  {CPUUsage: 25, MemoryUsage: 512, PlayerCount: 100, UpdatedAt: now},
				"server": {CPUUsage: 75, MemoryUsage: 256, PlayerCount: 4, UpdatedAt: now},
			},
			nonProxyMetrics: map[string]cache.ServerMetrics{
				"server":  {CPUUsage: 75, MemoryUsage: 256, PlayerCount: 4, UpdatedAt: now},
				"server2": {CPUUsage: 50, MemoryUsage: 128, PlayerCount: 3, UpdatedAt: now},
			},
			want: statsMetricsSummary{
				totalPlayers:   7,
				averageCPU:     50,
				totalMemoryUse: 768,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := summarizeMetrics(tt.metrics, tt.nonProxyMetrics, now)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("summarizeMetrics() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestMapCloudStats(t *testing.T) {
	t.Parallel()

	dbStats := db.GetNetworkStatsRow{
		TotalServers:         11,
		ActiveServers:        4,
		TotalMemoryAllocated: int32(8192),
		TotalPlayerCapacity:  float64(20),
		ServersQueued:        1,
		ServersPreparing:     2,
		ServersStarting:      3,
		ServersAvailable:     1,
		ServersIngame:        1,
		ServersStopping:      4,
		ServersStopped:       5,
		TotalGroups:          6,
		ActiveGroups:         7,
		TotalPersistent:      8,
		ActivePersistent:     9,
		TotalHosts:           10,
		ActiveHosts:          11,
		TotalHostMemory:      int(32768),
	}
	metrics := statsMetricsSummary{
		totalPlayers:   5,
		averageCPU:     12.5,
		totalMemoryUse: 1024.5,
	}

	want := models.CloudStats{
		Servers: models.ServerStats{
			Total:  11,
			Active: 4,
			ByState: models.ServersByState{
				Queued:    1,
				Preparing: 2,
				Starting:  3,
				Available: 1,
				Ingame:    1,
				Stopping:  4,
				Stopped:   5,
			},
		},
		Players: models.PlayerStats{
			Online:             5,
			Capacity:           20,
			UtilizationPercent: 25,
		},
		ServerGroups: models.GroupStats{
			Total:  6,
			Active: 7,
		},
		PersistentServers: models.PersistentStats{
			Total:  8,
			Active: 9,
		},
		Serverhosts: models.ServerhostStats{
			Total:               10,
			Active:              11,
			TotalMemoryCapacity: 32768,
		},
		Resources: models.ResourceStats{
			MemoryAllocatedMB: 8192,
			MemoryUsedMB:      1024.5,
			AverageCPUPercent: 12.5,
		},
		Health: models.HealthStatus{
			Status:               "operational",
			HealthyServerPercent: 50,
		},
	}

	got := mapCloudStats(dbStats, metrics)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mapCloudStats() = %#v, want %#v", got, want)
	}
}

func TestStatsPercentageAndHealthStatusEdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		activeServers  int64
		healthyServers int64
		wantPercent    float64
		wantStatus     string
	}{
		{
			name:       "no active servers is down",
			wantStatus: "down",
		},
		{
			name:           "below half healthy is degraded",
			activeServers:  4,
			healthyServers: 1,
			wantPercent:    25,
			wantStatus:     "degraded",
		},
		{
			name:           "exactly half healthy is operational",
			activeServers:  4,
			healthyServers: 2,
			wantPercent:    50,
			wantStatus:     "operational",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			gotPercent := percentage(tt.healthyServers, tt.activeServers)
			if gotPercent != tt.wantPercent {
				t.Fatalf("percentage() = %v, want %v", gotPercent, tt.wantPercent)
			}
			if gotStatus := classifyStatsHealth(tt.activeServers, gotPercent); gotStatus != tt.wantStatus {
				t.Fatalf("classifyStatsHealth() = %q, want %q", gotStatus, tt.wantStatus)
			}
		})
	}
}
