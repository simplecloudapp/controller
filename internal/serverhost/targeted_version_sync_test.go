package serverhost

import (
	"context"
	"testing"
	"time"

	"controller-v2/internal/registry"

	"github.com/jackc/pgx/v5/pgtype"
)

type fakeTargetedVersionSyncQueries struct {
	callCount   int
	updatedRows int64
	lastVersion pgtype.Text
}

func (f *fakeTargetedVersionSyncQueries) SyncServerhostTargetedVersion(_ context.Context, targetedVersion pgtype.Text) (int64, error) {
	f.callCount++
	f.lastVersion = targetedVersion
	return f.updatedRows, nil
}

type fakeTargetedVersionRegistryClient struct {
	callCount       int
	latest          string
	lastContextMark string
}

func (f *fakeTargetedVersionRegistryClient) GetLatestVersion(ctx context.Context, _ string) (string, error) {
	f.callCount++
	f.lastContextMark, _ = ctx.Value(targetedVersionContextKey{}).(string)
	return f.latest, nil
}

type targetedVersionContextKey struct{}

func TestTargetedVersionSyncJobRunIfDue(t *testing.T) {
	start := time.Date(2026, 2, 21, 12, 0, 0, 0, time.UTC)
	now := start

	queries := &fakeTargetedVersionSyncQueries{updatedRows: 3}
	registry := &fakeTargetedVersionRegistryClient{latest: "2.1.0"}

	job := &TargetedVersionSyncJob{
		queries:        queries,
		registryClient: registry,
		nowFn:          func() time.Time { return now },
		interval:       2 * time.Minute,
	}

	ctx := context.WithValue(context.Background(), targetedVersionContextKey{}, "request")

	ran, err := job.RunIfDue(ctx)
	if err != nil {
		t.Fatalf("RunIfDue() error = %v", err)
	}
	if !ran {
		t.Fatalf("RunIfDue() ran = false, want true")
	}
	if registry.callCount != 1 {
		t.Fatalf("registry call count = %d, want 1", registry.callCount)
	}
	if registry.lastContextMark != "request" {
		t.Fatalf("registry context marker = %q, want request", registry.lastContextMark)
	}
	if queries.callCount != 1 {
		t.Fatalf("query call count = %d, want 1", queries.callCount)
	}
	if !queries.lastVersion.Valid || queries.lastVersion.String != "2.1.0" {
		t.Fatalf("synced version = %#v, want valid 2.1.0", queries.lastVersion)
	}

	now = now.Add(30 * time.Second)
	ran, err = job.RunIfDue(context.Background())
	if err != nil {
		t.Fatalf("RunIfDue() second run error = %v", err)
	}
	if ran {
		t.Fatalf("RunIfDue() second run ran = true, want false")
	}
	if registry.callCount != 1 {
		t.Fatalf("registry call count after skipped run = %d, want 1", registry.callCount)
	}
}

func TestTargetedVersionSyncJobRunIfDueSkipsEmptyLatestVersion(t *testing.T) {
	queries := &fakeTargetedVersionSyncQueries{}
	job := &TargetedVersionSyncJob{
		queries:        queries,
		registryClient: &fakeTargetedVersionRegistryClient{latest: ""},
		nowFn:          time.Now,
		interval:       2 * time.Minute,
	}

	ran, err := job.RunIfDue(context.Background())
	if err != nil {
		t.Fatalf("RunIfDue() error = %v", err)
	}
	if !ran {
		t.Fatalf("RunIfDue() ran = false, want true")
	}
	if queries.callCount != 0 {
		t.Fatalf("query call count = %d, want 0", queries.callCount)
	}
}

func TestTargetedVersionSyncIntervalOutlastsRegistryCache(t *testing.T) {
	// A longer cache would serve stale versions and stretch the sync interval.
	if registry.CacheDuration >= defaultTargetedVersionSyncInterval {
		t.Fatalf(
			"registry.CacheDuration = %s, want shorter than sync interval %s",
			registry.CacheDuration,
			defaultTargetedVersionSyncInterval,
		)
	}
}
