package app

import (
	"context"
	"sync"
	"time"
)

// leaderWork executes maintenance serially with at most one pending run.
// The election worker requests runs; on leadership loss it cancels active work
// and discards pending requests.
// Cancellation is cooperative: execute must honor its context and return.
type leaderWork struct {
	requests chan struct{}

	// mu protects activeCancel, which is shared by the election and leader workers.
	mu           sync.Mutex
	activeCancel context.CancelFunc
}

func newLeaderWork() *leaderWork {
	return &leaderWork{requests: make(chan struct{}, 1)}
}

func (w *leaderWork) requestRun() {
	requestRun(w.requests)
}

func (w *leaderWork) discardPending() {
	select {
	case <-w.requests:
	default:
	}
}

func (w *leaderWork) cancelActive() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.activeCancel != nil {
		w.activeCancel()
	}
}

func (w *leaderWork) run(
	ctx context.Context,
	timeout time.Duration,
	execute func(context.Context),
) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.requests:
			if ctx.Err() != nil {
				return
			}
			taskCtx, cancel := context.WithTimeout(ctx, timeout)
			w.mu.Lock()
			w.activeCancel = cancel
			w.mu.Unlock()

			execute(taskCtx)
			cancel()

			w.mu.Lock()
			w.activeCancel = nil
			w.mu.Unlock()
		}
	}
}
