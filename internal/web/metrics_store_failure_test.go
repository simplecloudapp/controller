package web

import (
	"context"
	"errors"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/clock"
	"controller-v2/internal/db"
	"controller-v2/internal/models"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failingWebMetricsStore struct {
	cache.MetricsStore
	metrics map[string]cache.ServerMetrics
	err     error
}

func (s failingWebMetricsStore) GetServerMetrics(_ context.Context, serverID string) (cache.ServerMetrics, error) {
	if s.err != nil {
		return cache.ServerMetrics{}, s.err
	}
	metrics, ok := s.metrics[serverID]
	if !ok {
		return cache.ServerMetrics{}, cache.ErrKeyNotFound
	}
	return metrics, nil
}

func (s failingWebMetricsStore) GetBulkServerMetrics(_ context.Context, serverIDs []string) (map[string]cache.ServerMetrics, error) {
	if s.err != nil {
		return nil, s.err
	}
	result := make(map[string]cache.ServerMetrics)
	for _, serverID := range serverIDs {
		if metrics, ok := s.metrics[serverID]; ok {
			result[serverID] = metrics
		}
	}
	return result, nil
}

func TestLoadStatsMetricsReturnsBackendFailure(t *testing.T) {
	backendErr := errors.New("valkey unavailable")

	metrics, err := loadStatsMetrics(
		t.Context(),
		failingWebMetricsStore{err: backendErr},
		[]string{"server-1"},
		[]string{"server-1"},
		time.Now(),
	)

	assert.Equal(t, statsMetricsSummary{}, metrics)
	require.ErrorIs(t, err, backendErr)
}

func TestMergeServerGroupPlayerStatsDistinguishesMissFromBackendFailure(t *testing.T) {
	now := time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC)
	server := db.GetRunningServersByGroupsByNetworkRow{
		ID:            pgtype.UUID{Bytes: [16]byte{15: 1}, Valid: true},
		ServerGroupID: pgtype.UUID{Bytes: [16]byte{15: 2}, Valid: true},
	}

	for _, test := range []struct {
		name      string
		metrics   map[string]cache.ServerMetrics
		wantCount int
	}{
		{
			name: "fresh observation contributes players",
			metrics: map[string]cache.ServerMetrics{
				server.ID.String(): {PlayerCount: 12, UpdatedAt: now.Add(-cache.DefaultMetricsFreshness)},
			},
			wantCount: 12,
		},
		{
			name: "stale retained observation contributes no players",
			metrics: map[string]cache.ServerMetrics{
				server.ID.String(): {PlayerCount: 12, UpdatedAt: now.Add(-cache.DefaultMetricsFreshness - time.Nanosecond)},
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := &HTTPNetworkScopedRequest{
				metricsStore: failingWebMetricsStore{metrics: test.metrics},
				clock:        clock.NewFixed(now),
			}
			stats := make(map[string]models.ServerGroupStats)

			err := request.mergeServerGroupPlayerStats(t.Context(), stats, []db.GetRunningServersByGroupsByNetworkRow{server})

			require.NoError(t, err)
			assert.Equal(t, test.wantCount, stats[server.ServerGroupID.String()].OnlinePlayers)
		})
	}

	t.Run("missing observation contributes no players", func(t *testing.T) {
		request := &HTTPNetworkScopedRequest{
			metricsStore: failingWebMetricsStore{err: cache.ErrKeyNotFound},
		}
		stats := make(map[string]models.ServerGroupStats)

		err := request.mergeServerGroupPlayerStats(t.Context(), stats, []db.GetRunningServersByGroupsByNetworkRow{server})

		require.NoError(t, err)
		assert.Zero(t, stats[server.ServerGroupID.String()].OnlinePlayers)
	})

	t.Run("backend failure is returned", func(t *testing.T) {
		backendErr := errors.New("valkey unavailable")
		request := &HTTPNetworkScopedRequest{
			metricsStore: failingWebMetricsStore{err: backendErr},
		}

		err := request.mergeServerGroupPlayerStats(
			t.Context(),
			make(map[string]models.ServerGroupStats),
			[]db.GetRunningServersByGroupsByNetworkRow{server},
		)

		require.ErrorIs(t, err, backendErr)
	})
}

func TestPersistentServerPlayerCountsDistinguishFreshStaleMissAndBackendFailure(t *testing.T) {
	now := time.Now()
	backendErr := errors.New("valkey unavailable")
	servers := []db.ListActiveServersForPersistentServerPlayerCountRow{{
		ID:                 pgtype.UUID{Bytes: [16]byte{15: 3}, Valid: true},
		PersistentServerID: pgtype.UUID{Bytes: [16]byte{15: 4}, Valid: true},
	}}

	serverID := servers[0].ID.String()
	persistentServerID := servers[0].PersistentServerID.String()

	tests := []struct {
		name      string
		store     cache.MetricsStore
		wantCount int
		wantErr   error
	}{
		{
			name: "fresh observation contributes players",
			store: failingWebMetricsStore{metrics: map[string]cache.ServerMetrics{
				serverID: {PlayerCount: 9, UpdatedAt: now.Add(-cache.DefaultMetricsFreshness)},
			}},
			wantCount: 9,
		},
		{
			name: "stale retained observation contributes no players",
			store: failingWebMetricsStore{metrics: map[string]cache.ServerMetrics{
				serverID: {PlayerCount: 9, UpdatedAt: now.Add(-cache.DefaultMetricsFreshness - time.Minute)},
			}},
		},
		{name: "missing observation contributes no players", store: failingWebMetricsStore{}},
		{name: "backend failure is returned", store: failingWebMetricsStore{err: backendErr}, wantErr: backendErr},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			counts, err := loadPersistentServerPlayerCountsFromMetrics(t.Context(), test.store, servers, now)

			if test.wantErr != nil {
				assert.Nil(t, counts)
				require.ErrorIs(t, err, test.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.wantCount, counts[persistentServerID])
		})
	}
}

func TestSummarizeMetricsExcludesStaleRetainedObservations(t *testing.T) {
	now := time.Now()
	fresh := cache.ServerMetrics{
		PlayerCount: 3,
		CPUUsage:    25,
		MemoryUsage: 256,
		UpdatedAt:   now.Add(-cache.DefaultMetricsFreshness),
	}
	stale := cache.ServerMetrics{
		PlayerCount: 99,
		CPUUsage:    100,
		MemoryUsage: 4096,
		UpdatedAt:   now.Add(-cache.DefaultMetricsFreshness - time.Minute),
	}

	summary := summarizeMetrics(
		map[string]cache.ServerMetrics{"fresh": fresh, "stale": stale},
		map[string]cache.ServerMetrics{"fresh": fresh, "stale": stale},
		now,
	)

	assert.Equal(t, int64(3), summary.totalPlayers)
	assert.InDelta(t, 25.0, summary.averageCPU, 0.001)
	assert.InDelta(t, 256.0, summary.totalMemoryUse, 0.001)
}
