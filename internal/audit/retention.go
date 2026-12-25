// Package audit records and retains network audit events.
package audit

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultRetentionDays applies when AUDIT_RETENTION_DAYS is unset or invalid.
	DefaultRetentionDays = 90
	// MaxRetentionDays bounds the setting (about 100 years) so the cutoff
	// arithmetic stays far from time.Duration overflow.
	MaxRetentionDays = 36500

	defaultRetentionBatchSize     = 1000
	defaultRetentionMaxBatches    = 20
	defaultRetentionInterval      = 24 * time.Hour
	defaultRetentionRetryInterval = 15 * time.Minute
)

// ParseRetentionDays interprets the AUDIT_RETENTION_DAYS value. An empty value
// selects DefaultRetentionDays. A non-integer, non-positive, or too-large value
// also selects the default and returns an error describing why the value was
// rejected, so the caller can log it and continue.
func ParseRetentionDays(raw string) (int, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return DefaultRetentionDays, nil
	}
	days, err := strconv.Atoi(value)
	if err != nil || days <= 0 || days > MaxRetentionDays {
		return DefaultRetentionDays, fmt.Errorf(
			"AUDIT_RETENTION_DAYS must be an integer from 1 to %d, got %q; using %d",
			MaxRetentionDays, raw, DefaultRetentionDays,
		)
	}
	return days, nil
}

// RetentionOutcome describes how a retention pass ended.
type RetentionOutcome string

const (
	// RetentionDrained means a batch came back short, so nothing expired remains.
	RetentionDrained RetentionOutcome = "drained"
	// RetentionPaused means the pass used its batch budget; more may remain.
	RetentionPaused RetentionOutcome = "paused"
	// RetentionFailed means a delete failed.
	RetentionFailed RetentionOutcome = "failed"
)

// RetentionPolicy holds the decisions of the retention job. It performs no I/O.
type RetentionPolicy struct {
	// Days is how long events are kept.
	Days int
	// BatchSize bounds the rows removed by one delete statement.
	BatchSize int32
	// MaxBatches bounds the deletes in one pass so a backlog cannot hold the
	// leader tick; the next tick resumes it.
	MaxBatches int
	// Interval separates a drained pass from the next pass.
	Interval time.Duration
	// RetryInterval separates a failed pass from the next attempt.
	RetryInterval time.Duration
}

// NewRetentionPolicy returns the production policy for the given retention period.
func NewRetentionPolicy(days int) RetentionPolicy {
	return RetentionPolicy{
		Days:          days,
		BatchSize:     defaultRetentionBatchSize,
		MaxBatches:    defaultRetentionMaxBatches,
		Interval:      defaultRetentionInterval,
		RetryInterval: defaultRetentionRetryInterval,
	}
}

// Cutoff returns the instant before which events have expired.
func (p RetentionPolicy) Cutoff(now time.Time) time.Time {
	return now.Add(-time.Duration(p.Days) * 24 * time.Hour)
}

// AfterBatch reports whether the pass ends after batchesRun deletes, the last
// of which removed deleted rows, and if so how.
func (p RetentionPolicy) AfterBatch(batchesRun int, deleted int64) (RetentionOutcome, bool) {
	if deleted < int64(p.BatchSize) {
		return RetentionDrained, true
	}
	if batchesRun >= p.MaxBatches {
		return RetentionPaused, true
	}
	return "", false
}

// AfterDeleteError classifies a failed delete. An error caused by the pass's
// own context ending (leader tick timeout or lost leadership) is a pause, so
// the next tick continues; any other error is a failure that backs off.
// ctxErr is the pass context's Err() at the time of the failure.
func (p RetentionPolicy) AfterDeleteError(deleteErr, ctxErr error) RetentionOutcome {
	if ctxErr != nil ||
		errors.Is(deleteErr, context.Canceled) ||
		errors.Is(deleteErr, context.DeadlineExceeded) {
		return RetentionPaused
	}
	return RetentionFailed
}

// NextRunAt returns when the pass that started at passStartedAt and ended with
// outcome should be followed by the next one. A paused pass is due again
// immediately so the next leader tick continues it.
func (p RetentionPolicy) NextRunAt(passStartedAt time.Time, outcome RetentionOutcome) time.Time {
	switch outcome {
	case RetentionDrained:
		return passStartedAt.Add(p.Interval)
	case RetentionPaused:
		return passStartedAt
	default:
		return passStartedAt.Add(p.RetryInterval)
	}
}
