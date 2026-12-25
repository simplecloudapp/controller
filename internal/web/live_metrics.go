package web

import (
	"time"

	"controller-v2/internal/cache"
)

// metricsAreFresh reports whether an observation is recent enough to project as
// current API state. Retention and freshness are intentionally separate.
func metricsAreFresh(metrics cache.ServerMetrics, now time.Time) bool {
	return cache.IsMetricsObservationFresh(metrics.UpdatedAt, now, cache.DefaultMetricsFreshness)
}
