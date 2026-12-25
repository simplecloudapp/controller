package readiness

import (
	"context"
	"sync"
	"time"
)

const (
	// tolerance covers the CPU bursts of the 2026-11-08 flood, which lasted
	// seconds and hit every replica at once through the shared Postgres and
	// Valkey. Marking all replicas unready for such a burst turns slow answers
	// into 503s for every network.
	tolerance = 15 * time.Second
	// interval and checkTimeout leave room for at least five runs inside the
	// tolerance, so a single slow run never decides alone.
	interval     = 2 * time.Second
	checkTimeout = 2 * time.Second
)

// CheckFunc tests one dependency. It must return once ctx is done.
type CheckFunc func(context.Context) error

// Monitor runs the checks in the background and keeps the latest State.
type Monitor struct {
	checks map[string]CheckFunc
	now    func() time.Time
	mu     sync.Mutex
	state  State
}

// NewMonitor tracks checks with the production tolerance.
func NewMonitor(checks map[string]CheckFunc, now func() time.Time) *Monitor {
	names := make([]string, 0, len(checks))
	for name := range checks {
		names = append(names, name)
	}
	return &Monitor{
		checks: checks,
		now:    now,
		state:  NewState(tolerance, names...),
	}
}

// Run checks every interval until ctx is done. The first round starts at
// once, so a healthy instance becomes ready without waiting an interval.
func (m *Monitor) Run(ctx context.Context) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		m.runRound(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Report returns the readiness decision at the current time.
func (m *Monitor) Report() Report {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.Report(m.now())
}

func (m *Monitor) runRound(ctx context.Context) {
	var wg sync.WaitGroup
	for name, check := range m.checks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.runAndRecord(ctx, name, check)
		}()
	}
	wg.Wait()
}

func (m *Monitor) runAndRecord(ctx context.Context, name string, check CheckFunc) {
	result := m.runCheck(ctx, check)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state = m.state.Record(name, result)
}

func (m *Monitor) runCheck(ctx context.Context, check CheckFunc) Result {
	checkCtx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	start := m.now()
	err := check(checkCtx)
	end := m.now()
	return Result{CheckedAt: end, Latency: end.Sub(start), Err: err}
}
