package audit

import (
	"context"
	"errors"
	"testing"
	"time"

	"controller-v2/internal/db"

	"github.com/stretchr/testify/require"
)

type fakeRetentionQueries struct {
	results []int64
	err     error
	calls   []db.DeleteAuditEventsOlderThanParams
	after   func()
}

func (f *fakeRetentionQueries) DeleteAuditEventsOlderThan(
	_ context.Context,
	arg db.DeleteAuditEventsOlderThanParams,
) (int64, error) {
	f.calls = append(f.calls, arg)
	if f.after != nil {
		f.after()
	}
	if f.err != nil {
		return 0, f.err
	}
	if len(f.results) == 0 {
		return 0, nil
	}
	deleted := f.results[0]
	f.results = f.results[1:]
	return deleted, nil
}

type steppingClock struct {
	now time.Time
}

func (c *steppingClock) Now() time.Time {
	return c.now
}

func testRetentionPolicy() RetentionPolicy {
	return RetentionPolicy{
		Days:          30,
		BatchSize:     10,
		MaxBatches:    3,
		Interval:      24 * time.Hour,
		RetryInterval: 15 * time.Minute,
	}
}

func TestRetentionJobDeletesBatchesUntilOneComesBackShort(t *testing.T) {
	start := time.Date(2026, time.October, 9, 3, 0, 0, 0, time.UTC)
	clock := &steppingClock{now: start}
	queries := &fakeRetentionQueries{results: []int64{10, 10, 4}}
	job := NewRetentionJob(queries, clock, testRetentionPolicy())

	ran, err := job.RunIfDue(t.Context())

	require.NoError(t, err)
	require.True(t, ran)
	require.Len(t, queries.calls, 3)
	for _, call := range queries.calls {
		require.Equal(t, int32(10), call.BatchSize)
		require.True(t, call.Cutoff.Valid)
		require.Equal(t, start.Add(-30*24*time.Hour), call.Cutoff.Time, "every batch uses one cutoff")
	}

	clock.now = start.Add(24*time.Hour - time.Second)
	ran, err = job.RunIfDue(t.Context())
	require.NoError(t, err)
	require.False(t, ran, "a drained pass waits a day")
	require.Len(t, queries.calls, 3)

	clock.now = start.Add(24 * time.Hour)
	ran, err = job.RunIfDue(t.Context())
	require.NoError(t, err)
	require.True(t, ran)
	require.Len(t, queries.calls, 4)
	require.Equal(t, clock.now.Add(-30*24*time.Hour), queries.calls[3].Cutoff.Time)
}

func TestRetentionJobPausesAtBatchBudgetAndResumesNextTick(t *testing.T) {
	start := time.Date(2026, time.October, 9, 3, 0, 0, 0, time.UTC)
	clock := &steppingClock{now: start}
	queries := &fakeRetentionQueries{results: []int64{10, 10, 10, 10, 0}}
	job := NewRetentionJob(queries, clock, testRetentionPolicy())

	ran, err := job.RunIfDue(t.Context())
	require.NoError(t, err)
	require.True(t, ran)
	require.Len(t, queries.calls, 3, "one pass stops at the batch budget")

	clock.now = start.Add(10 * time.Second)
	ran, err = job.RunIfDue(t.Context())
	require.NoError(t, err)
	require.True(t, ran, "a paused pass resumes on the next tick")
	require.Len(t, queries.calls, 5)

	clock.now = start.Add(time.Hour)
	ran, err = job.RunIfDue(t.Context())
	require.NoError(t, err)
	require.False(t, ran)
}

func TestRetentionJobRetriesFailedPassAfterDelay(t *testing.T) {
	start := time.Date(2026, time.October, 9, 3, 0, 0, 0, time.UTC)
	clock := &steppingClock{now: start}
	deleteErr := errors.New("database unavailable")
	queries := &fakeRetentionQueries{results: []int64{10}}
	job := NewRetentionJob(queries, clock, testRetentionPolicy())
	queries.after = func() {
		if len(queries.calls) == 2 {
			queries.err = deleteErr
		}
	}

	ran, err := job.RunIfDue(t.Context())
	require.ErrorIs(t, err, deleteErr)
	require.True(t, ran)
	require.Len(t, queries.calls, 2)

	queries.err = nil
	queries.after = nil
	clock.now = start.Add(15*time.Minute - time.Second)
	ran, err = job.RunIfDue(t.Context())
	require.NoError(t, err)
	require.False(t, ran)

	clock.now = start.Add(15 * time.Minute)
	ran, err = job.RunIfDue(t.Context())
	require.NoError(t, err)
	require.True(t, ran)
	require.Len(t, queries.calls, 3)
}

func TestRetentionJobStopsBetweenBatchesWhenCanceledAndStaysDue(t *testing.T) {
	start := time.Date(2026, time.October, 9, 3, 0, 0, 0, time.UTC)
	clock := &steppingClock{now: start}
	ctx, cancel := context.WithCancel(t.Context())
	queries := &fakeRetentionQueries{results: []int64{10, 10, 10}, after: cancel}
	job := NewRetentionJob(queries, clock, testRetentionPolicy())

	ran, err := job.RunIfDue(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, ran)
	require.Len(t, queries.calls, 1, "no batch starts after cancellation")

	queries.after = nil
	ran, err = job.RunIfDue(t.Context())
	require.NoError(t, err)
	require.True(t, ran, "an interrupted pass is still due")
}

func TestRetentionJobStaysDueWhenDeleteIsInterruptedByItsContext(t *testing.T) {
	for _, test := range []struct {
		name      string
		deleteErr error
		newCtx    func(context.Context) (context.Context, context.CancelFunc)
	}{
		{
			name:      "canceled",
			deleteErr: context.Canceled,
			newCtx:    context.WithCancel,
		},
		{
			name:      "deadline exceeded",
			deleteErr: context.DeadlineExceeded,
			newCtx: func(parent context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(parent, time.Hour)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			start := time.Date(2026, time.October, 9, 3, 0, 0, 0, time.UTC)
			clock := &steppingClock{now: start}
			ctx, cancel := test.newCtx(t.Context())
			defer cancel()
			queries := &fakeRetentionQueries{err: test.deleteErr, after: cancel}
			job := NewRetentionJob(queries, clock, testRetentionPolicy())

			ran, err := job.RunIfDue(ctx)
			require.ErrorIs(t, err, test.deleteErr)
			require.True(t, ran)
			require.Len(t, queries.calls, 1)

			queries.err = nil
			queries.after = nil
			clock.now = start.Add(10 * time.Second)
			ran, err = job.RunIfDue(t.Context())
			require.NoError(t, err)
			require.True(t, ran, "an interrupted delete must not wait for the failure backoff")
			require.Len(t, queries.calls, 2)
		})
	}
}
