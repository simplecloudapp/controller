package events

import (
	"context"
	"errors"
	"testing"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestResolveRuntimePlayers_DefaultsWhenNoMetricsStore(t *testing.T) {
	publisher := &EventPublisher{}
	server := testServer(50)

	playerCount, maxPlayers := publisher.resolveRuntimePlayers(server)
	require.Equal(t, int32(0), playerCount)
	require.Equal(t, int32(50), maxPlayers)
}

func TestResolveRuntimePlayers_UsesOnlyFreshMetrics(t *testing.T) {
	snapshotAt := time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		updatedAt time.Time
		want      int32
	}{
		{
			name:      "fresh observation",
			updatedAt: snapshotAt.Add(-time.Minute),
			want:      17,
		},
		{
			name:      "stale retained observation",
			updatedAt: snapshotAt.Add(-cache.DefaultMetricsFreshness - time.Nanosecond),
		},
		{
			name: "missing observation timestamp",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			publisher := &EventPublisher{
				metricsStore: &stubMetricsStore{
					metrics: cache.ServerMetrics{PlayerCount: 17, UpdatedAt: tt.updatedAt},
				},
			}

			playerCount, maxPlayers := publisher.resolveRuntimePlayersAt(testServer(80), snapshotAt)

			require.Equal(t, tt.want, playerCount)
			require.Equal(t, int32(80), maxPlayers)
		})
	}
}

func TestResolveRuntimePlayers_UsesZeroWhenMetricsMissing(t *testing.T) {
	publisher := &EventPublisher{
		metricsStore: &stubMetricsStore{
			err: cache.ErrKeyNotFound,
		},
	}
	server := testServer(60)

	playerCount, maxPlayers := publisher.resolveRuntimePlayers(server)
	require.Equal(t, int32(0), playerCount)
	require.Equal(t, int32(60), maxPlayers)
}

func TestInt64ToInt32Clamped(t *testing.T) {
	require.Equal(t, int32(42), int64ToInt32Clamped(42))
	require.Equal(t, int32(maxInt32), int64ToInt32Clamped(maxInt32+1))
	require.Equal(t, int32(minInt32), int64ToInt32Clamped(minInt32-1))
}

func testServer(maxPlayers int64) *db.Server {
	return &db.Server{
		ID:         pgtype.UUID{Bytes: uuid.New(), Valid: true},
		MaxPlayers: maxPlayers,
	}
}

type stubMetricsStore struct {
	metrics cache.ServerMetrics
	err     error
}

func (s *stubMetricsStore) SetServerMetrics(context.Context, string, cache.ServerMetrics) error {
	return nil
}

func (s *stubMetricsStore) GetServerMetrics(context.Context, string) (cache.ServerMetrics, error) {
	if s.err != nil {
		return cache.ServerMetrics{}, s.err
	}
	return s.metrics, nil
}

func (s *stubMetricsStore) GetBulkServerMetrics(context.Context, []string) (map[string]cache.ServerMetrics, error) {
	return map[string]cache.ServerMetrics{}, nil
}

func (s *stubMetricsStore) SetServerHeapUsage(context.Context, string, float64) error {
	return nil
}

func (s *stubMetricsStore) GetServerHeapUsage(context.Context, string) (*float64, error) {
	return nil, nil
}

func (s *stubMetricsStore) SetPlayerCount(context.Context, string, int64) error {
	return nil
}

func (s *stubMetricsStore) GetPlayerCount(context.Context, string) (int64, error) {
	if s.err != nil && !errors.Is(s.err, cache.ErrKeyNotFound) {
		return 0, s.err
	}
	return s.metrics.PlayerCount, nil
}

func (s *stubMetricsStore) SetServerActivity(context.Context, string, time.Time) error {
	return nil
}

func (s *stubMetricsStore) GetServerActivity(context.Context, string) (time.Time, error) {
	return time.Time{}, nil
}

func (s *stubMetricsStore) DeleteServerData(context.Context, string) error {
	return nil
}

func (s *stubMetricsStore) Close() error {
	return nil
}
