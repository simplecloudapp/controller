package cache

import (
	"context"
	"errors"
	"testing"
	"time"
)

type failingMetricsBackend struct {
	getErr    error
	deleteErr error
}

type recordingMetricsBackend struct {
	failingMetricsBackend
	ttls []time.Duration
}

func TestIsMetricsObservationFresh(t *testing.T) {
	snapshotAt := time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		updatedAt time.Time
		want      bool
	}{
		{name: "fresh", updatedAt: snapshotAt.Add(-time.Minute), want: true},
		{name: "fresh at boundary", updatedAt: snapshotAt.Add(-DefaultMetricsFreshness), want: true},
		{name: "stale beyond boundary", updatedAt: snapshotAt.Add(-DefaultMetricsFreshness - time.Nanosecond)},
		{name: "future timestamp", updatedAt: snapshotAt.Add(time.Nanosecond)},
		{name: "missing timestamp"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsMetricsObservationFresh(tt.updatedAt, snapshotAt, DefaultMetricsFreshness); got != tt.want {
				t.Fatalf("IsMetricsObservationFresh() = %t, want %t", got, tt.want)
			}
		})
	}
}

func (s *recordingMetricsBackend) Set(_ context.Context, _ string, _ interface{}, ttl time.Duration) error {
	s.ttls = append(s.ttls, ttl)
	return nil
}

func (s failingMetricsBackend) Set(context.Context, string, interface{}, time.Duration) error {
	return nil
}

func (s failingMetricsBackend) Get(context.Context, string, interface{}) error {
	return s.getErr
}

func (s failingMetricsBackend) Delete(context.Context, string) error {
	return s.deleteErr
}

func (failingMetricsBackend) Exists(context.Context, string) bool { return false }
func (failingMetricsBackend) Close() error                        { return nil }

func TestMetricsStoreBulkReadDistinguishesMissesFromBackendFailure(t *testing.T) {
	t.Run("miss remains an absent observation", func(t *testing.T) {
		store := NewMetricsStore(failingMetricsBackend{getErr: ErrKeyNotFound}, time.Minute)

		metrics, err := store.GetBulkServerMetrics(t.Context(), []string{"server-1"})

		if err != nil {
			t.Fatalf("GetBulkServerMetrics() error = %v", err)
		}
		if len(metrics) != 0 {
			t.Fatalf("GetBulkServerMetrics() = %#v, want no observation", metrics)
		}
	})

	t.Run("backend outage is returned", func(t *testing.T) {
		backendErr := errors.New("valkey unavailable")
		store := NewMetricsStore(failingMetricsBackend{getErr: backendErr}, time.Minute)

		metrics, err := store.GetBulkServerMetrics(t.Context(), []string{"server-1"})

		if metrics != nil {
			t.Fatalf("GetBulkServerMetrics() = %#v, want nil after backend failure", metrics)
		}
		if !errors.Is(err, backendErr) {
			t.Fatalf("GetBulkServerMetrics() error = %v, want backend failure", err)
		}
	})
}

func TestMetricsStoreDeleteReturnsBackendFailure(t *testing.T) {
	backendErr := errors.New("valkey unavailable")
	store := NewMetricsStore(failingMetricsBackend{deleteErr: backendErr}, time.Minute)

	err := store.DeleteServerData(t.Context(), "server-1")

	if !errors.Is(err, backendErr) {
		t.Fatalf("DeleteServerData() error = %v, want backend failure", err)
	}
}

func TestMetricsStoreUsesRetentionForEveryObservationKey(t *testing.T) {
	backend := &recordingMetricsBackend{}
	store := NewMetricsStore(backend, 0)

	if err := store.SetServerMetrics(t.Context(), "server-1", ServerMetrics{}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPlayerCount(t.Context(), "server-1", 0); err != nil {
		t.Fatal(err)
	}
	if err := store.SetServerActivity(t.Context(), "server-1", time.Time{}); err != nil {
		t.Fatal(err)
	}

	if len(backend.ttls) != 3 {
		t.Fatalf("recorded TTLs = %v, want three writes", backend.ttls)
	}
	for _, ttl := range backend.ttls {
		if ttl != DefaultMetricsRetention {
			t.Fatalf("metrics TTL = %v, want retention %v", ttl, DefaultMetricsRetention)
		}
	}
}

func TestServerHeapUsageExpiresAfterItsOwnRetention(t *testing.T) {
	backend := &recordingMetricsBackend{}
	store := NewMetricsStore(backend, 0)

	if err := store.SetServerHeapUsage(t.Context(), "server-1", 384.5); err != nil {
		t.Fatal(err)
	}

	wantRetention := 2 * time.Minute
	if len(backend.ttls) != 1 || backend.ttls[0] != wantRetention {
		t.Fatalf("recorded TTLs = %v, want one write with %v", backend.ttls, wantRetention)
	}
}

func TestGetServerHeapUsageReturnsStoredValue(t *testing.T) {
	store := NewMetricsStore(NewMemoryStore(time.Minute, 10), 0)
	t.Cleanup(func() { _ = store.Close() })
	if err := store.SetServerHeapUsage(t.Context(), "server-1", 384.5); err != nil {
		t.Fatal(err)
	}

	heapUsageMB, err := store.GetServerHeapUsage(t.Context(), "server-1")

	if err != nil {
		t.Fatalf("GetServerHeapUsage() error = %v", err)
	}
	if heapUsageMB == nil || *heapUsageMB != 384.5 {
		t.Fatalf("GetServerHeapUsage() = %v, want 384.5", heapUsageMB)
	}
}

func TestGetServerHeapUsageDistinguishesMissFromBackendFailure(t *testing.T) {
	t.Run("miss is no value", func(t *testing.T) {
		store := NewMetricsStore(failingMetricsBackend{getErr: ErrKeyNotFound}, time.Minute)

		heapUsageMB, err := store.GetServerHeapUsage(t.Context(), "server-1")

		if err != nil || heapUsageMB != nil {
			t.Fatalf("GetServerHeapUsage() = %v, %v, want nil, nil", heapUsageMB, err)
		}
	})

	t.Run("backend outage is returned", func(t *testing.T) {
		backendErr := errors.New("valkey unavailable")
		store := NewMetricsStore(failingMetricsBackend{getErr: backendErr}, time.Minute)

		_, err := store.GetServerHeapUsage(t.Context(), "server-1")

		if !errors.Is(err, backendErr) {
			t.Fatalf("GetServerHeapUsage() error = %v, want backend failure", err)
		}
	})
}

func TestMetricsStoreRetainsAnObservationBeyondItsFreshnessWindow(t *testing.T) {
	const (
		freshness = 20 * time.Millisecond
		retention = 500 * time.Millisecond
	)
	backend := NewMemoryStore(retention, 10)
	store := NewMetricsStore(backend, retention)
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	})

	if err := store.SetServerMetrics(t.Context(), "server-1", ServerMetrics{PlayerCount: 7}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * freshness)

	metrics, err := store.GetServerMetrics(t.Context(), "server-1")
	if err != nil {
		t.Fatalf("GetServerMetrics() after freshness window error = %v", err)
	}
	if metrics.PlayerCount != 7 {
		t.Fatalf("retained player count = %d, want 7", metrics.PlayerCount)
	}
	if age := time.Since(metrics.UpdatedAt); age <= freshness {
		t.Fatalf("observation age = %v, want older than freshness %v", age, freshness)
	}
}
