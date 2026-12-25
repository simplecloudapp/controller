package audit

import (
	"context"
	"fmt"
	"time"

	"controller-v2/internal/db"
	"controller-v2/internal/logger"

	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
)

type retentionQueries interface {
	DeleteAuditEventsOlderThan(ctx context.Context, arg db.DeleteAuditEventsOlderThanParams) (int64, error)
}

type retentionClock interface {
	Now() time.Time
}

// RetentionJob deletes expired audit events across all networks. It must only
// run on the elected leader; the leader tick provides that gate.
type RetentionJob struct {
	queries   retentionQueries
	clock     retentionClock
	policy    RetentionPolicy
	nextRunAt time.Time
}

// NewRetentionJob creates a retention job that is due immediately.
func NewRetentionJob(queries retentionQueries, clock retentionClock, policy RetentionPolicy) *RetentionJob {
	return &RetentionJob{queries: queries, clock: clock, policy: policy}
}

// RunIfDue runs one retention pass when due. It deletes in batches until a
// batch comes back short, the pass's batch budget is used, or a delete fails.
func (j *RetentionJob) RunIfDue(ctx context.Context) (bool, error) {
	startedAt := j.clock.Now()
	if startedAt.Before(j.nextRunAt) {
		return false, nil
	}

	cutoff := j.policy.Cutoff(startedAt)
	params := db.DeleteAuditEventsOlderThanParams{
		Cutoff:    pgtype.Timestamptz{Time: cutoff, Valid: true},
		BatchSize: j.policy.BatchSize,
	}
	var total int64
	for batchesRun := 1; ; batchesRun++ {
		if err := ctx.Err(); err != nil {
			// Not the job's fault: stay due so the next leader tick continues.
			j.nextRunAt = j.policy.NextRunAt(startedAt, RetentionPaused)
			j.logPass(RetentionPaused, cutoff, total, batchesRun-1)
			return true, err
		}
		deleted, err := j.queries.DeleteAuditEventsOlderThan(ctx, params)
		if err != nil {
			outcome := j.policy.AfterDeleteError(err, ctx.Err())
			j.nextRunAt = j.policy.NextRunAt(startedAt, outcome)
			j.logPass(outcome, cutoff, total, batchesRun)
			return true, fmt.Errorf("delete expired audit events: %w", err)
		}
		total += deleted
		if outcome, done := j.policy.AfterBatch(batchesRun, deleted); done {
			j.nextRunAt = j.policy.NextRunAt(startedAt, outcome)
			j.logPass(outcome, cutoff, total, batchesRun)
			return true, nil
		}
	}
}

func (j *RetentionJob) logPass(outcome RetentionOutcome, cutoff time.Time, deleted int64, batches int) {
	logger.Info(
		"Audit event retention pass finished",
		zap.String("outcome", string(outcome)),
		zap.Int64("deleted_events", deleted),
		zap.Int("batches", batches),
		zap.Int("retention_days", j.policy.Days),
		zap.Time("cutoff", cutoff),
		zap.Time("next_run_at", j.nextRunAt),
	)
}
