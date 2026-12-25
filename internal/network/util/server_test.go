package util

import (
	"testing"
	"time"

	"controller-v2/internal/cache"
)

func TestNewServerWithMetricsDistinguishesAvailabilityAndAge(t *testing.T) {
	now := time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		updatedAt time.Time
		want      bool
	}{
		{
			name:      "observed zero-player metrics are recent",
			updatedAt: now.Add(-time.Minute),
			want:      true,
		},
		{name: "missing observation remains unknown"},
		{
			name:      "old observation is stale",
			updatedAt: now.Add(-10 * time.Minute),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := NewServerWithMetrics(nil, cache.ServerMetrics{UpdatedAt: tt.updatedAt}, now)
			if server.MetricsFresh != tt.want {
				t.Fatalf("MetricsFresh = %t, want %t", server.MetricsFresh, tt.want)
			}
			if !server.SnapshotAt.Equal(now) {
				t.Fatalf("SnapshotAt = %v, want %v", server.SnapshotAt, now)
			}
		})
	}
}
