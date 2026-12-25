package app

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLeaderWorkerTimesOutAndRecovers(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	work := newLeaderWork()
	executions := make(chan int, 2)
	timeoutErr := make(chan error, 1)
	returned := make(chan struct{})
	calls := 0
	go func() {
		work.run(ctx, 20*time.Millisecond, func(taskCtx context.Context) {
			calls++
			executions <- calls
			if calls == 1 {
				<-taskCtx.Done()
				timeoutErr <- taskCtx.Err()
			}
		})
		close(returned)
	}()
	t.Cleanup(func() {
		cancel()
		waitSignal(t, returned, "leader worker leaked")
	})

	work.requestRun()
	if got := waitValue(t, executions, "leader work did not start"); got != 1 {
		t.Fatalf("first leader execution = %d; want 1", got)
	}
	if err := waitValue(t, timeoutErr, "leader work did not time out"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("leader work context error = %v; want deadline exceeded", err)
	}
	work.requestRun()
	if got := waitValue(t, executions, "leader worker did not recover after timeout"); got != 2 {
		t.Fatalf("second leader execution = %d; want 2", got)
	}
	cancel()
	waitSignal(t, returned, "leader worker did not stop")
}
