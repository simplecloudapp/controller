// Package app coordinates the controller's recurring runtime work and shutdown.
package app

import (
	"context"
	"sync"
	"time"

	"controller-v2/internal/election"
	"controller-v2/internal/leader"
	"controller-v2/internal/logger"
	"controller-v2/internal/presence"
	"controller-v2/internal/reconciliation"
	"controller-v2/internal/telemetry"

	"go.opentelemetry.io/otel/trace"
)

const (
	defaultTickInterval     = 5 * time.Second
	defaultPresenceInterval = time.Minute
	defaultLeaderEveryTicks = 2

	// Leave time before the next election at the default five-second interval.
	defaultElectionTimeout = 4 * time.Second

	// Keep each maintenance pass shorter than the 30-second database lease.
	// Leadership loss is handled separately by canceling active work.
	defaultLeaderWorkTimeout = 25 * time.Second
)

// LoopConfig controls scheduling while preserving production defaults when
// omitted or left at zero values.
type LoopConfig struct {
	TickInterval     time.Duration
	PresenceInterval time.Duration
	LeaderEveryTicks int
}

type executor interface {
	Execute(ctx context.Context)
}

type leaderTickExecutor interface {
	ExecuteTick(ctx context.Context)
}

type elector interface {
	TryElection(ctx context.Context) (bool, error)
	TryRunAsLeader(fn func()) bool
}

type reconcilerTickSpanStarter interface {
	StartReconcilerTickSpan(ctx context.Context) (context.Context, trace.Span)
}

// Loop schedules reconciliation, election, leader, and presence work.
type Loop struct {
	reconciliationExecutor executor
	presenceReconciler     executor
	election               elector
	leaderTick             leaderTickExecutor
	telemetry              reconcilerTickSpanStarter
	config                 LoopConfig
	electionTimeout        time.Duration
	leaderWorkTimeout      time.Duration

	// A field, unlike the other workers' requests, because the NATS handler
	// requests through it and can do so before the loop runs.
	clusterLeaveElectionRequests chan struct{}

	// Test hook: signals that election bookkeeping and leader scheduling are complete.
	onElectionProcessed func()
}

// NewLoop creates a controller work loop with the supplied collaborators.
func NewLoop(
	reconciliationExecutor *reconciliation.Executor,
	presenceReconciler *presence.Executor,
	election *election.LeaderElection,
	leaderTick *leader.Tick,
	telemetry telemetry.Telemetry,
	configs ...LoopConfig,
) *Loop {
	return &Loop{
		reconciliationExecutor: reconciliationExecutor,
		presenceReconciler:     presenceReconciler,
		election:               election,
		leaderTick:             leaderTick,
		telemetry:              telemetry,
		config:                 normalizeLoopConfig(configs),
		electionTimeout:        defaultElectionTimeout,
		leaderWorkTimeout:      defaultLeaderWorkTimeout,

		clusterLeaveElectionRequests: make(chan struct{}, 1),
	}
}

// RequestElectionAfterClusterLeave makes the loop run an election at once. If
// this controller is leader after it, leader work runs without waiting for the
// tick count. A request while one is pending is dropped, because the pending
// election runs after this leave and sees it. It never blocks, so the NATS
// handler may call it at any time, also before the loop runs.
func (l *Loop) RequestElectionAfterClusterLeave() {
	requestRun(l.clusterLeaveElectionRequests)
}

// RunLoop executes scheduled controller work until ctx is canceled.
func (l *Loop) RunLoop(ctx context.Context) {
	logger.Info("Starting controller loop")

	ticker := time.NewTicker(l.config.TickInterval)
	defer ticker.Stop()
	presenceTicker := time.NewTicker(l.config.PresenceInterval)
	defer presenceTicker.Stop()

	l.runLoop(ctx, ticker.C, presenceTicker.C)
}

// runLoop starts four workers and routes requests from two timers.
// Controller ticks request election and server reconciliation; presence ticks
// request player reconciliation. Successful elections also schedule leader
// maintenance: every few controller ticks, and at once after a cluster leave.
func (l *Loop) runLoop(
	ctx context.Context,
	controllerTicks <-chan time.Time,
	presenceTicks <-chan time.Time,
) {
	leaderWork := newLeaderWork()
	_, _ = l.tryElection(ctx)
	if ctx.Err() != nil {
		return
	}

	// Each worker runs serially; its buffer holds at most one pending run.
	tickElectionRequests := make(chan struct{}, 1)
	reconciliationRequests := make(chan struct{}, 1)
	presenceRequests := make(chan struct{}, 1)

	var workers sync.WaitGroup
	workers.Go(func() {
		l.runElectionWorker(ctx, tickElectionRequests, leaderWork)
	})
	workers.Go(func() {
		l.runReconciliationWorker(ctx, reconciliationRequests)
	})
	workers.Go(func() {
		l.runPresenceWorker(ctx, presenceRequests)
	})
	workers.Go(func() {
		leaderWork.run(
			ctx,
			l.leaderWorkTimeout,
			l.executeLeaderTickIfLeader,
		)
	})

	for {
		select {
		case <-ctx.Done():
			workers.Wait()
			return
		case <-controllerTicks:
			requestRun(tickElectionRequests)
			requestRun(reconciliationRequests)
		case <-presenceTicks:
			requestRun(presenceRequests)
		}
	}
}

func (l *Loop) runElectionWorker(
	ctx context.Context,
	tickElectionRequests <-chan struct{},
	leaderWork *leaderWork,
) {
	leaderTickCounter := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-tickElectionRequests:
			leaderTickCounter = l.processTickElection(ctx, leaderWork, leaderTickCounter)
		case <-l.clusterLeaveElectionRequests:
			l.processClusterLeaveElection(ctx, leaderWork)
			// The next timed leader work comes a full cadence after this one.
			leaderTickCounter = 0
		}
		if l.onElectionProcessed != nil {
			l.onElectionProcessed()
		}
	}
}

func (l *Loop) processTickElection(ctx context.Context, leaderWork *leaderWork, leaderTickCounter int) int {
	if !l.confirmLeadershipOrStopLeaderWork(ctx, leaderWork) {
		return 0
	}

	nextCounter, shouldRun := nextLeaderTickCounter(
		leaderTickCounter,
		l.config.LeaderEveryTicks,
	)
	if shouldRun {
		leaderWork.requestRun()
	}
	return nextCounter
}

// processClusterLeaveElection requests leader work without waiting for the
// tick count, because the leave has freed networks that have no owner until
// the leader assigns them.
func (l *Loop) processClusterLeaveElection(ctx context.Context, leaderWork *leaderWork) {
	if l.confirmLeadershipOrStopLeaderWork(ctx, leaderWork) {
		leaderWork.requestRun()
	}
}

// confirmLeadershipOrStopLeaderWork runs an election and returns true when
// this controller is leader after it. Otherwise it stops all leader work.
func (l *Loop) confirmLeadershipOrStopLeaderWork(ctx context.Context, leaderWork *leaderWork) bool {
	isLeader, err := l.tryElection(ctx)
	if err != nil || !isLeader {
		leaderWork.cancelActive()
		leaderWork.discardPending()
		return false
	}
	return true
}

func (l *Loop) tryElection(ctx context.Context) (bool, error) {
	electionCtx, cancel := context.WithTimeout(ctx, l.electionTimeout)
	defer cancel()
	return l.election.TryElection(electionCtx)
}

func (l *Loop) executeLeaderTickIfLeader(ctx context.Context) {
	// Leadership may have changed since this run was queued.
	l.election.TryRunAsLeader(func() {
		l.leaderTick.ExecuteTick(ctx)
	})
}

func (l *Loop) runReconciliationWorker(ctx context.Context, requests <-chan struct{}) {
	loopLogger := logger.WithRateLimit("controller_loop")
	for {
		select {
		case <-ctx.Done():
			return
		case <-requests:
			loopLogger.Debug("Controller loop tick")
			tickCtx, span := l.telemetry.StartReconcilerTickSpan(ctx)
			l.reconciliationExecutor.Execute(tickCtx)
			span.End()
		}
	}
}

func (l *Loop) runPresenceWorker(ctx context.Context, requests <-chan struct{}) {
	if l.presenceReconciler == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-requests:
			l.presenceReconciler.Execute(ctx)
		}
	}
}

// requestRun queues a run without blocking. Callers use a one-slot buffer
// so additional requests are ignored while a run is already pending.
func requestRun(requests chan<- struct{}) {
	select {
	case requests <- struct{}{}:
	default:
		// A run is already queued.
	}
}

func normalizeLoopConfig(configs []LoopConfig) LoopConfig {
	config := LoopConfig{
		TickInterval:     defaultTickInterval,
		PresenceInterval: defaultPresenceInterval,
		LeaderEveryTicks: defaultLeaderEveryTicks,
	}
	if len(configs) == 0 {
		return config
	}
	if configs[0].TickInterval > 0 {
		config.TickInterval = configs[0].TickInterval
	}
	if configs[0].PresenceInterval > 0 {
		config.PresenceInterval = configs[0].PresenceInterval
	}
	if configs[0].LeaderEveryTicks > 0 {
		config.LeaderEveryTicks = configs[0].LeaderEveryTicks
	}
	return config
}

func nextLeaderTickCounter(counter int, leaderEveryNTicks int) (int, bool) {
	counter++
	if counter >= leaderEveryNTicks {
		return 0, true
	}
	return counter, false
}
