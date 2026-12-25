package serverhost

import (
	"context"
	"controller-v2/internal/logger"
	"controller-v2/internal/registry"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

const defaultTargetedVersionSyncInterval = 15 * time.Second

type targetedVersionSyncQueries interface {
	SyncServerhostTargetedVersion(ctx context.Context, targetedVersion pgtype.Text) (int64, error)
}

type targetedVersionRegistryClient interface {
	GetLatestVersion(ctx context.Context, appSlug string) (string, error)
}

// TargetedVersionSyncJob periodically aligns serverhosts with the latest registry version.
type TargetedVersionSyncJob struct {
	queries        targetedVersionSyncQueries
	registryClient targetedVersionRegistryClient
	nowFn          func() time.Time
	interval       time.Duration
	lastRunAt      time.Time
}

// NewTargetedVersionSyncJob creates a periodic targeted-version synchronization job.
func NewTargetedVersionSyncJob(queries targetedVersionSyncQueries) *TargetedVersionSyncJob {
	return &TargetedVersionSyncJob{
		queries:        queries,
		registryClient: registry.NewClient(),
		nowFn:          time.Now,
		interval:       defaultTargetedVersionSyncInterval,
	}
}

// RunIfDue synchronizes the targeted version when the job interval has elapsed.
func (s *TargetedVersionSyncJob) RunIfDue(ctx context.Context) (bool, error) {
	now := s.nowFn()
	if !s.lastRunAt.IsZero() && now.Sub(s.lastRunAt) < s.interval {
		return false, nil
	}
	s.lastRunAt = now

	latestVersion, err := s.registryClient.GetLatestVersion(ctx, serverhostAppSlug)
	if err != nil {
		return true, fmt.Errorf("get latest serverhost version: %w", err)
	}
	if latestVersion == "" {
		return true, nil
	}

	updatedRows, err := s.queries.SyncServerhostTargetedVersion(ctx, pgtype.Text{
		String: latestVersion,
		Valid:  true,
	})
	if err != nil {
		return true, fmt.Errorf("sync targeted serverhost version: %w", err)
	}

	logger.Info(
		"Synchronized serverhost targeted version",
		zap.String("targeted_version", latestVersion),
		zap.Int64("updated_serverhosts", updatedRows),
	)

	return true, nil
}
