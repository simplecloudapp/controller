package audit

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParseRetentionDays(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name     string
		raw      string
		wantDays int
		wantErr  bool
	}{
		{name: "unset uses the default silently", raw: "", wantDays: DefaultRetentionDays},
		{name: "blank uses the default silently", raw: "   ", wantDays: DefaultRetentionDays},
		{name: "positive integer", raw: "30", wantDays: 30},
		{name: "surrounding whitespace is ignored", raw: " 7 ", wantDays: 7},
		{name: "one day", raw: "1", wantDays: 1},
		{name: "upper bound", raw: "36500", wantDays: MaxRetentionDays},
		{name: "zero falls back", raw: "0", wantDays: DefaultRetentionDays, wantErr: true},
		{name: "negative falls back", raw: "-5", wantDays: DefaultRetentionDays, wantErr: true},
		{name: "above the bound falls back", raw: "36501", wantDays: DefaultRetentionDays, wantErr: true},
		{name: "overflowing integer falls back", raw: "99999999999999999999", wantDays: DefaultRetentionDays, wantErr: true},
		{name: "not a number falls back", raw: "ninety", wantDays: DefaultRetentionDays, wantErr: true},
		{name: "duration syntax falls back", raw: "90d", wantDays: DefaultRetentionDays, wantErr: true},
		{name: "fraction falls back", raw: "1.5", wantDays: DefaultRetentionDays, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			days, err := ParseRetentionDays(test.raw)

			require.Equal(t, test.wantDays, days)
			if test.wantErr {
				require.Error(t, err)
				require.Contains(t, err.Error(), "AUDIT_RETENTION_DAYS")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestRetentionPolicyCutoffSubtractsWholeDays(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.October, 9, 13, 14, 15, 16, time.UTC)

	require.Equal(t,
		time.Date(2026, time.July, 11, 13, 14, 15, 16, time.UTC),
		NewRetentionPolicy(90).Cutoff(now))
	require.Equal(t,
		time.Date(2026, time.October, 8, 13, 14, 15, 16, time.UTC),
		NewRetentionPolicy(1).Cutoff(now))
	require.True(t, NewRetentionPolicy(MaxRetentionDays).Cutoff(now).Before(now),
		"the largest allowed period must not overflow into the future")
}

func TestRetentionPolicyAfterBatch(t *testing.T) {
	t.Parallel()

	policy := RetentionPolicy{BatchSize: 100, MaxBatches: 3}
	for _, test := range []struct {
		name        string
		batchesRun  int
		deleted     int64
		wantDone    bool
		wantOutcome RetentionOutcome
	}{
		{name: "empty batch drains", batchesRun: 1, deleted: 0, wantDone: true, wantOutcome: RetentionDrained},
		{name: "short batch drains", batchesRun: 1, deleted: 99, wantDone: true, wantOutcome: RetentionDrained},
		{name: "full batch continues", batchesRun: 1, deleted: 100},
		{name: "full batch below the budget continues", batchesRun: 2, deleted: 100},
		{name: "full batch at the budget pauses", batchesRun: 3, deleted: 100, wantDone: true, wantOutcome: RetentionPaused},
		{name: "short batch at the budget drains", batchesRun: 3, deleted: 1, wantDone: true, wantOutcome: RetentionDrained},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			outcome, done := policy.AfterBatch(test.batchesRun, test.deleted)

			require.Equal(t, test.wantDone, done)
			require.Equal(t, test.wantOutcome, outcome)
		})
	}
}

func TestRetentionPolicyAfterDeleteError(t *testing.T) {
	t.Parallel()

	policy := NewRetentionPolicy(DefaultRetentionDays)
	databaseErr := errors.New("relation is locked")
	for _, test := range []struct {
		name      string
		deleteErr error
		ctxErr    error
		want      RetentionOutcome
	}{
		{name: "database error with live context fails", deleteErr: databaseErr, want: RetentionFailed},
		{name: "canceled delete pauses", deleteErr: context.Canceled, want: RetentionPaused},
		{name: "timed out delete pauses", deleteErr: context.DeadlineExceeded, want: RetentionPaused},
		{
			name:      "wrapped cancellation pauses",
			deleteErr: fmt.Errorf("query: %w", context.Canceled),
			want:      RetentionPaused,
		},
		{
			name:      "any error after the context ended pauses",
			deleteErr: errors.New("conn closed"),
			ctxErr:    context.DeadlineExceeded,
			want:      RetentionPaused,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, test.want, policy.AfterDeleteError(test.deleteErr, test.ctxErr))
		})
	}
}

func TestRetentionPolicyNextRunAt(t *testing.T) {
	t.Parallel()

	startedAt := time.Date(2026, time.October, 9, 0, 0, 0, 0, time.UTC)
	policy := NewRetentionPolicy(DefaultRetentionDays)

	require.Equal(t, startedAt.Add(24*time.Hour), policy.NextRunAt(startedAt, RetentionDrained),
		"a drained pass runs again about daily")
	require.Equal(t, startedAt, policy.NextRunAt(startedAt, RetentionPaused),
		"a paused pass is due again on the next tick")
	require.Equal(t, startedAt.Add(15*time.Minute), policy.NextRunAt(startedAt, RetentionFailed),
		"a failed pass retries after a short delay")
}
