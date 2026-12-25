package cache

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	// DefaultMetricsFreshness is how long an observation may inform live capacity decisions.
	DefaultMetricsFreshness = 5 * time.Minute
	// DefaultMetricsRetention keeps the last observation available long enough for
	// the one-hour inactive-server policy to make progress after reporting stops.
	DefaultMetricsRetention = 2 * time.Hour
	// serverHeapUsageRetention is also the freshness limit. A server that reports
	// heap does so at least every 30 seconds, so its value expires after several
	// missed reports.
	serverHeapUsageRetention = 2 * time.Minute
)

// IsMetricsObservationFresh reports whether an observation is present, no
// older than maxAge, and not after the supplied snapshot time.
func IsMetricsObservationFresh(updatedAt, snapshotAt time.Time, maxAge time.Duration) bool {
	if updatedAt.IsZero() || updatedAt.After(snapshotAt) {
		return false
	}
	return snapshotAt.Sub(updatedAt) <= maxAge
}

// LoadFreshServerMetrics distinguishes an absent or stale observation from a
// backend failure. Callers can safely use metrics only when fresh is true.
func LoadFreshServerMetrics(
	ctx context.Context,
	store MetricsStore,
	serverID string,
	now time.Time,
) (metrics ServerMetrics, fresh bool, err error) {
	metrics, err = store.GetServerMetrics(ctx, serverID)
	if errors.Is(err, ErrKeyNotFound) {
		return ServerMetrics{}, false, nil
	}
	if err != nil {
		return ServerMetrics{}, false, fmt.Errorf("get metrics for server %s: %w", serverID, err)
	}
	fresh = IsMetricsObservationFresh(metrics.UpdatedAt, now, DefaultMetricsFreshness)
	return metrics, fresh, nil
}

// metricsStore implements MetricsStore using a Store backend
type metricsStore struct {
	store     Store
	retention time.Duration
}

// NewMetricsStore creates a new MetricsStore using the provided Store
func NewMetricsStore(store Store, retention time.Duration) MetricsStore {
	if retention == 0 {
		retention = DefaultMetricsRetention
	}

	return &metricsStore{
		store:     store,
		retention: retention,
	}
}

// SetServerMetrics stores complete server metrics
func (m *metricsStore) SetServerMetrics(ctx context.Context, serverID string, metrics ServerMetrics) error {
	key := fmt.Sprintf("server:%s:metrics", serverID)
	metrics.UpdatedAt = time.Now()
	return m.store.Set(ctx, key, metrics, m.retention)
}

// GetServerMetrics retrieves complete server metrics
func (m *metricsStore) GetServerMetrics(ctx context.Context, serverID string) (ServerMetrics, error) {
	key := fmt.Sprintf("server:%s:metrics", serverID)
	var metrics ServerMetrics
	err := m.store.Get(ctx, key, &metrics)
	if err != nil {
		return ServerMetrics{}, err
	}
	return metrics, nil
}

// GetBulkServerMetrics retrieves metrics for multiple servers at once
func (m *metricsStore) GetBulkServerMetrics(ctx context.Context, serverIDs []string) (map[string]ServerMetrics, error) {
	result := make(map[string]ServerMetrics, len(serverIDs))
	for _, serverID := range serverIDs {
		metrics, err := m.GetServerMetrics(ctx, serverID)
		if err != nil {
			if errors.Is(err, ErrKeyNotFound) {
				continue
			}
			return nil, fmt.Errorf("get metrics for server %s: %w", serverID, err)
		}
		result[serverID] = metrics
	}
	return result, nil
}

// SetServerHeapUsage keeps heap usage apart from ServerMetrics, because each
// status report rewrites that whole entry and would drop a value stored in it.
func (m *metricsStore) SetServerHeapUsage(ctx context.Context, serverID string, heapUsageMB float64) error {
	return m.store.Set(ctx, serverHeapUsageKey(serverID), heapUsageMB, serverHeapUsageRetention)
}

func (m *metricsStore) GetServerHeapUsage(ctx context.Context, serverID string) (*float64, error) {
	var heapUsageMB float64
	err := m.store.Get(ctx, serverHeapUsageKey(serverID), &heapUsageMB)
	if errors.Is(err, ErrKeyNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get heap usage for server %s: %w", serverID, err)
	}
	return &heapUsageMB, nil
}

func serverHeapUsageKey(serverID string) string {
	return fmt.Sprintf("server:%s:heap-usage", serverID)
}

// SetPlayerCount stores just the player count for a server
func (m *metricsStore) SetPlayerCount(ctx context.Context, serverID string, count int64) error {
	key := fmt.Sprintf("server:%s:players", serverID)
	data := map[string]interface{}{
		"player_count": count,
		"updated_at":   time.Now(),
	}
	return m.store.Set(ctx, key, data, m.retention)
}

// GetPlayerCount retrieves just the player count for a server
func (m *metricsStore) GetPlayerCount(ctx context.Context, serverID string) (int64, error) {
	key := fmt.Sprintf("server:%s:players", serverID)
	var data map[string]interface{}
	err := m.store.Get(ctx, key, &data)
	if err != nil {
		return 0, err
	}

	count, ok := data["player_count"].(float64) // JSON numbers are float64
	if !ok {
		return 0, fmt.Errorf("invalid player count data")
	}

	return int64(count), nil
}

// SetServerActivity stores the last activity timestamp for a server
func (m *metricsStore) SetServerActivity(ctx context.Context, serverID string, timestamp time.Time) error {
	key := fmt.Sprintf("server:%s:activity", serverID)
	data := map[string]interface{}{
		"last_activity": timestamp,
		"updated_at":    time.Now(),
	}
	return m.store.Set(ctx, key, data, m.retention)
}

// GetServerActivity retrieves the last activity timestamp for a server
func (m *metricsStore) GetServerActivity(ctx context.Context, serverID string) (time.Time, error) {
	key := fmt.Sprintf("server:%s:activity", serverID)
	var data map[string]interface{}
	err := m.store.Get(ctx, key, &data)
	if err != nil {
		return time.Time{}, err
	}

	activityStr, ok := data["last_activity"].(string)
	if !ok {
		return time.Time{}, fmt.Errorf("invalid last activity data")
	}

	return time.Parse(time.RFC3339, activityStr)
}

// DeleteServerData removes all cached data for a server
func (m *metricsStore) DeleteServerData(ctx context.Context, serverID string) error {
	keys := []string{
		fmt.Sprintf("server:%s:metrics", serverID),
		serverHeapUsageKey(serverID),
		fmt.Sprintf("server:%s:players", serverID),
		fmt.Sprintf("server:%s:activity", serverID),
	}

	for _, key := range keys {
		if err := m.store.Delete(ctx, key); err != nil {
			return fmt.Errorf("delete metrics key %s: %w", key, err)
		}
	}

	return nil
}

// Close closes the underlying store
func (m *metricsStore) Close() error {
	return m.store.Close()
}
