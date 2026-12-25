package util

import (
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/db"
)

// ServerWithMetrics combines a server record with its latest metrics.
type ServerWithMetrics struct {
	*db.Server
	Metrics      cache.ServerMetrics
	SnapshotAt   time.Time
	MetricsFresh bool
}

// NewServerWithMetrics creates a server snapshot with one consistent observation time.
func NewServerWithMetrics(server *db.Server, metrics cache.ServerMetrics, snapshotAt time.Time) ServerWithMetrics {
	return ServerWithMetrics{
		Server:       server,
		Metrics:      metrics,
		SnapshotAt:   snapshotAt,
		MetricsFresh: cache.IsMetricsObservationFresh(metrics.UpdatedAt, snapshotAt, cache.DefaultMetricsFreshness),
	}
}
