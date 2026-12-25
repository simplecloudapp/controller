package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"controller-v2/internal/logger"

	"go.opentelemetry.io/otel/trace"
)

type synchronizedTestBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *synchronizedTestBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(data)
}

func (b *synchronizedTestBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buffer.Reset()
}

func (b *synchronizedTestBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

var appLogs synchronizedTestBuffer

func TestMain(m *testing.M) {
	logger.InitializeWithWriter("debug", &appLogs)
	os.Exit(m.Run())
}

func TestNormalizeLoopConfigAppliesPositiveOverrides(t *testing.T) {
	config := normalizeLoopConfig([]LoopConfig{{
		TickInterval:     100 * time.Millisecond,
		PresenceInterval: time.Second,
		LeaderEveryTicks: 1,
	}})

	if config.TickInterval != 100*time.Millisecond {
		t.Errorf("tick interval = %s; want 100ms", config.TickInterval)
	}
	if config.PresenceInterval != time.Second {
		t.Errorf("presence interval = %s; want 1s", config.PresenceInterval)
	}
	if config.LeaderEveryTicks != 1 {
		t.Errorf("leader cadence = %d; want every tick", config.LeaderEveryTicks)
	}
}

func TestRunLoopPerformsInitialElectionBeforeScheduledWork(t *testing.T) {
	initialStarted := make(chan struct{})
	releaseInitial := make(chan struct{})
	order := make(chan string, 2)
	elector := newFakeElector(func(_ context.Context, call int) (bool, error) {
		if call == 1 {
			close(initialStarted)
			<-releaseInitial
		}
		order <- "election"
		return false, nil
	})
	loop := newTestLoop(elector)
	loop.presenceReconciler = executorFunc(func(context.Context) { order <- "presence" })
	presenceTicks := make(chan time.Time, 1)
	presenceTicks <- time.Time{}
	ctx, cancel := context.WithCancel(t.Context())
	returned := make(chan struct{})
	go func() {
		loop.runLoop(ctx, make(chan time.Time), presenceTicks)
		close(returned)
	}()

	waitSignal(t, initialStarted, "initial election did not start")
	assertNoSignal(t, order, "scheduled work ran before initial election completed")
	close(releaseInitial)
	if got := waitValue(t, order, "initial election did not complete"); got != "election" {
		t.Fatalf("first completed work = %q; want election", got)
	}
	if got := waitValue(t, order, "presence did not run"); got != "presence" {
		t.Fatalf("second completed work = %q; want presence", got)
	}
	cancel()
	waitSignal(t, returned, "loop did not join after cancellation")
}

func TestRunLoopUsesSuccessfulLeaderElectionCadence(t *testing.T) {
	elector := newFakeElector(func(context.Context, int) (bool, error) { return true, nil })
	reconciliations := make(chan struct{}, 2)
	leaderTicks := make(chan struct{}, 1)
	loop := newTestLoop(elector)
	loop.reconciliationExecutor = executorFunc(func(ctx context.Context) {
		if ctx.Value(loopContextKey{}) != "reconciler tick" {
			t.Errorf("reconciliation context value = %v", ctx.Value(loopContextKey{}))
		}
		reconciliations <- struct{}{}
	})
	loop.leaderTick = leaderTickFunc(func(context.Context) { leaderTicks <- struct{}{} })
	run := startTestLoop(t, loop)

	waitElection(t, elector, 1)
	run.controllerTickAndWaitForElection(t, elector, 2)
	waitSignal(t, reconciliations, "first reconciliation did not run")
	if got := elector.leaderRunCount(); got != 0 {
		t.Fatalf("leader runs after first processed election tick = %d; want 0", got)
	}

	run.controllerTickAndWaitForElection(t, elector, 3)
	waitSignal(t, reconciliations, "second reconciliation did not run")
	waitSignal(t, leaderTicks, "leader work did not run after two successful election ticks")
	if got := elector.leaderRunCount(); got != 1 {
		t.Fatalf("leader runs after second processed election tick = %d; want 1", got)
	}
	run.stop(t)
}

func TestLeaderCadenceResetsWhenElectionDoesNotConfirmLeadership(t *testing.T) {
	for _, interrupted := range []electionResult{
		{isLeader: false},
		{err: errors.New("database unavailable")},
	} {
		name := "leadership loss"
		if interrupted.err != nil {
			name = "election error"
		}
		t.Run(name, func(t *testing.T) {
			elector := newSequenceElector(
				electionResult{isLeader: true},
				electionResult{isLeader: true},
				interrupted,
				electionResult{isLeader: true},
				electionResult{isLeader: true},
			)
			leaderTicks := make(chan struct{}, 1)
			loop := newTestLoop(elector)
			loop.leaderTick = leaderTickFunc(func(context.Context) { leaderTicks <- struct{}{} })
			run := startTestLoop(t, loop)
			waitElection(t, elector, 1)

			for call := 2; call <= 4; call++ {
				run.controllerTickAndWaitForElection(t, elector, call)
				if got := elector.leaderRunCount(); got != 0 {
					t.Fatalf("leader runs after processed election %d = %d; want 0", call, got)
				}
			}
			run.controllerTickAndWaitForElection(t, elector, 5)
			waitSignal(t, leaderTicks, "two renewed leader ticks did not trigger leader work")
			if got := elector.leaderRunCount(); got != 1 {
				t.Fatalf("leader runs after renewed cadence = %d; want 1", got)
			}
			run.stop(t)
		})
	}
}

func TestClusterLeaveMakesLeaderRunLeaderWorkWithoutWaitingForTheTickCount(t *testing.T) {
	elector := newFakeElector(func(context.Context, int) (bool, error) { return true, nil })
	leaderTicks := make(chan struct{}, 1)
	loop := newTestLoop(elector)
	loop.leaderTick = leaderTickFunc(func(context.Context) { leaderTicks <- struct{}{} })
	run := startTestLoop(t, loop)
	waitElection(t, elector, 1)

	loop.RequestElectionAfterClusterLeave()

	waitElection(t, elector, 2)
	waitSignal(t, leaderTicks, "leader work did not run after a cluster leave")
	run.stop(t)
}

func TestClusterLeaveElectionRequestsLeaderWorkOnlyWhenLeader(t *testing.T) {
	tests := []struct {
		name                  string
		result                electionResult
		wantPendingLeaderWork int
	}{
		{name: "leader", result: electionResult{isLeader: true}, wantPendingLeaderWork: 1},
		{name: "not leader", result: electionResult{isLeader: false}, wantPendingLeaderWork: 0},
		{name: "election error", result: electionResult{err: errors.New("database unavailable")}, wantPendingLeaderWork: 0},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			loop := newTestLoop(newSequenceElector(test.result))
			leaderWork := newLeaderWork()

			loop.processClusterLeaveElection(t.Context(), leaderWork)

			if pending := len(leaderWork.requests); pending != test.wantPendingLeaderWork {
				t.Fatalf("pending leader work = %d; want %d", pending, test.wantPendingLeaderWork)
			}
		})
	}
}

// The test runs the election worker alone and reads its leader work requests,
// because with a leader worker running, "no leader work after this tick" could
// only be checked by waiting.
func TestClusterLeaveRestartsTheLeaderTickCount(t *testing.T) {
	elector := newFakeElector(func(context.Context, int) (bool, error) { return true, nil })
	loop := newTestLoop(elector)
	electionProcessed := make(chan struct{}, 1)
	loop.onElectionProcessed = func() { electionProcessed <- struct{}{} }
	tickElectionRequests := make(chan struct{}, 1)
	leaderWork := newLeaderWork()
	ctx, cancel := context.WithCancel(t.Context())
	returned := make(chan struct{})
	go func() {
		loop.runElectionWorker(ctx, tickElectionRequests, leaderWork)
		close(returned)
	}()
	t.Cleanup(func() {
		cancel()
		waitSignal(t, returned, "election worker did not return")
	})
	processTickElection := func() {
		tickElectionRequests <- struct{}{}
		waitSignal(t, electionProcessed, "tick election was not processed")
	}

	processTickElection()
	if takeLeaderWorkRequest(leaderWork) {
		t.Fatal("leader work was requested after one of two ticks")
	}
	loop.RequestElectionAfterClusterLeave()
	waitSignal(t, electionProcessed, "cluster leave election was not processed")
	if !takeLeaderWorkRequest(leaderWork) {
		t.Fatal("leader work was not requested after the cluster leave")
	}
	processTickElection()
	if takeLeaderWorkRequest(leaderWork) {
		t.Fatal("leader work was requested one tick after the cluster leave")
	}
	processTickElection()
	if !takeLeaderWorkRequest(leaderWork) {
		t.Fatal("leader work was not requested two ticks after the cluster leave")
	}
}

func TestBlockedJobsDoNotDelayElection(t *testing.T) {
	tests := []struct {
		name  string
		start func(*testing.T, *testLoopRun, <-chan struct{})
	}{
		{
			name: "reconciliation",
			start: func(t *testing.T, run *testLoopRun, started <-chan struct{}) {
				run.controllerTick(t)
				waitSignal(t, started, "reconciliation did not start")
			},
		},
		{
			name: "presence",
			start: func(t *testing.T, run *testLoopRun, started <-chan struct{}) {
				run.presenceTick(t)
				waitSignal(t, started, "presence did not start")
			},
		},
		{
			name: "leader work",
			start: func(t *testing.T, run *testLoopRun, started <-chan struct{}) {
				run.controllerTick(t)
				waitSignal(t, started, "leader work did not start")
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			elector := newFakeElector(func(context.Context, int) (bool, error) { return true, nil })
			started := make(chan struct{}, 1)
			release := make(chan struct{})
			blocked := func(ctx context.Context) {
				started <- struct{}{}
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
			loop := newTestLoop(elector)
			loop.config.LeaderEveryTicks = 1
			switch test.name {
			case "reconciliation":
				loop.reconciliationExecutor = executorFunc(blocked)
			case "presence":
				loop.presenceReconciler = executorFunc(blocked)
			case "leader work":
				loop.leaderTick = leaderTickFunc(blocked)
			}
			run := startTestLoop(t, loop)
			waitElection(t, elector, 1)

			test.start(t, run, started)
			if test.name != "presence" {
				waitElection(t, elector, 2)
			}
			completedBefore := elector.callCount()
			run.controllerTick(t)
			waitElection(t, elector, completedBefore+1)
			close(release)
			run.stop(t)
		})
	}
}

func TestWorkersCoalesceTriggersWithoutOverlapping(t *testing.T) {
	for _, worker := range []string{"election", "reconciliation", "presence"} {
		t.Run(worker, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			requests := make(chan struct{}, 1)
			started := make(chan int, 2)
			releaseFirst := make(chan struct{})
			returned := make(chan struct{})
			calls := 0
			block := func(ctx context.Context) {
				calls++
				started <- calls
				if calls == 1 {
					select {
					case <-releaseFirst:
					case <-ctx.Done():
					}
					return
				}
				<-ctx.Done()
			}
			elector := newFakeElector(func(ctx context.Context, _ int) (bool, error) {
				block(ctx)
				return true, nil
			})
			loop := newTestLoop(elector)
			loop.reconciliationExecutor = executorFunc(block)
			loop.presenceReconciler = executorFunc(block)

			go func() {
				switch worker {
				case "election":
					loop.runElectionWorker(ctx, requests, newLeaderWork())
				case "reconciliation":
					loop.runReconciliationWorker(ctx, requests)
				case "presence":
					loop.runPresenceWorker(ctx, requests)
				}
				close(returned)
			}()
			t.Cleanup(func() {
				cancel()
				waitSignal(t, returned, worker+" worker leaked")
			})

			requestRun(requests)
			if got := waitValue(t, started, worker+" did not start"); got != 1 {
				t.Fatalf("first %s call = %d; want 1", worker, got)
			}
			for range 3 {
				requestRun(requests)
			}
			close(releaseFirst)
			if got := waitValue(t, started, "coalesced "+worker+" did not start"); got != 2 {
				t.Fatalf("coalesced %s call = %d; want 2", worker, got)
			}
			cancel()
			waitSignal(t, returned, worker+" worker did not stop")
			if calls != 2 {
				t.Fatalf("%s calls = %d; want one active plus one coalesced call", worker, calls)
			}
		})
	}
}

func TestLeaderTriggersCoalesceWhileWorkIsActive(t *testing.T) {
	elector := newFakeElector(func(context.Context, int) (bool, error) { return true, nil })
	firstRelease := make(chan struct{})
	leaderStarted := make(chan int, 2)
	calls := 0
	loop := newTestLoop(elector)
	loop.config.LeaderEveryTicks = 1
	loop.leaderTick = leaderTickFunc(func(ctx context.Context) {
		calls++
		leaderStarted <- calls
		if calls == 1 {
			select {
			case <-firstRelease:
			case <-ctx.Done():
			}
			return
		}
		<-ctx.Done()
	})
	run := startTestLoop(t, loop)
	waitElection(t, elector, 1)

	run.controllerTick(t)
	waitElection(t, elector, 2)
	if got := waitValue(t, leaderStarted, "first leader task did not start"); got != 1 {
		t.Fatalf("first leader call = %d; want 1", got)
	}
	for call := 3; call <= 5; call++ {
		run.controllerTick(t)
		waitElection(t, elector, call)
	}
	close(firstRelease)
	if got := waitValue(t, leaderStarted, "coalesced leader task did not start"); got != 2 {
		t.Fatalf("coalesced leader call = %d; want 2", got)
	}
	run.stop(t)
	if calls != 2 {
		t.Fatalf("leader calls = %d; want one active plus one coalesced call", calls)
	}
}

func TestLeadershipLossOrElectionErrorCancelsLeaderWork(t *testing.T) {
	tests := []struct {
		name   string
		result electionResult
	}{
		{name: "leadership loss", result: electionResult{isLeader: false}},
		{name: "election error", result: electionResult{err: errors.New("database unavailable")}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			elector := newSequenceElector(
				electionResult{isLeader: true},
				electionResult{isLeader: true},
				test.result,
			)
			leaderStarted := make(chan struct{})
			leaderCanceled := make(chan struct{})
			loop := newTestLoop(elector)
			loop.config.LeaderEveryTicks = 1
			loop.leaderTick = leaderTickFunc(func(ctx context.Context) {
				close(leaderStarted)
				<-ctx.Done()
				close(leaderCanceled)
			})
			run := startTestLoop(t, loop)
			waitElection(t, elector, 1)

			run.controllerTick(t)
			waitElection(t, elector, 2)
			waitSignal(t, leaderStarted, "leader work did not start")
			run.controllerTick(t)
			waitElection(t, elector, 3)
			waitSignal(t, leaderCanceled, "leader work was not canceled")
			run.stop(t)
		})
	}
}

func TestElectionWorkerTimesOutAndRecovers(t *testing.T) {
	timeoutErr := make(chan error, 1)
	elector := newFakeElector(func(ctx context.Context, call int) (bool, error) {
		if call == 1 {
			<-ctx.Done()
			timeoutErr <- ctx.Err()
			return false, ctx.Err()
		}
		return false, nil
	})
	loop := newTestLoop(elector)
	loop.electionTimeout = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	requests := make(chan struct{}, 1)
	returned := make(chan struct{})
	go func() {
		loop.runElectionWorker(ctx, requests, newLeaderWork())
		close(returned)
	}()
	t.Cleanup(func() {
		cancel()
		waitSignal(t, returned, "election worker leaked")
	})

	requestRun(requests)
	if err := waitValue(t, timeoutErr, "election did not time out"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("election context error = %v; want deadline exceeded", err)
	}
	waitElection(t, elector, 1)
	requestRun(requests)
	waitElection(t, elector, 2)
	cancel()
	waitSignal(t, returned, "election worker did not stop")
}

func TestShutdownCancelsActiveWorkAndJoinsWorkers(t *testing.T) {
	elector := newFakeElector(func(context.Context, int) (bool, error) { return true, nil })
	started := make(chan string, 3)
	canceled := make(chan string, 3)
	allowFinish := make(chan struct{})
	blockingJob := func(name string) func(context.Context) {
		return func(ctx context.Context) {
			started <- name
			<-ctx.Done()
			canceled <- name
			<-allowFinish
		}
	}
	loop := newTestLoop(elector)
	loop.config.LeaderEveryTicks = 1
	loop.reconciliationExecutor = executorFunc(blockingJob("reconciliation"))
	loop.presenceReconciler = executorFunc(blockingJob("presence"))
	loop.leaderTick = leaderTickFunc(blockingJob("leader"))
	run := startTestLoop(t, loop)
	waitElection(t, elector, 1)
	run.controllerTick(t)
	waitElection(t, elector, 2)
	run.presenceTick(t)
	waitNames(t, started, "reconciliation", "presence", "leader")

	run.cancel()
	waitNames(t, canceled, "reconciliation", "presence", "leader")
	assertNoSignal(t, run.returned, "loop returned before active workers finished")
	close(allowFinish)
	waitSignal(t, run.returned, "loop did not join workers after shutdown")
}

func TestNextLeaderTickCounter(t *testing.T) {
	tests := []struct {
		counter   int
		every     int
		wantCount int
		wantRun   bool
	}{
		{counter: 0, every: 2, wantCount: 1},
		{counter: 1, every: 2, wantCount: 0, wantRun: true},
		{counter: 0, every: 1, wantCount: 0, wantRun: true},
		{counter: 3, every: 2, wantCount: 0, wantRun: true},
	}

	for _, test := range tests {
		gotCount, gotRun := nextLeaderTickCounter(test.counter, test.every)
		if gotCount != test.wantCount || gotRun != test.wantRun {
			t.Fatalf(
				"nextLeaderTickCounter(%d, %d) = (%d, %t); want (%d, %t)",
				test.counter,
				test.every,
				gotCount,
				gotRun,
				test.wantCount,
				test.wantRun,
			)
		}
	}
}

type loopContextKey struct{}

type executorFunc func(context.Context)

func (f executorFunc) Execute(ctx context.Context) { f(ctx) }

type leaderTickFunc func(context.Context)

func (f leaderTickFunc) ExecuteTick(ctx context.Context) { f(ctx) }

type contextSpanStarter struct{}

func (contextSpanStarter) StartReconcilerTickSpan(ctx context.Context) (context.Context, trace.Span) {
	return context.WithValue(ctx, loopContextKey{}, "reconciler tick"), trace.SpanFromContext(ctx)
}

type electionResult struct {
	isLeader bool
	err      error
}

type fakeElector struct {
	mu          sync.Mutex
	tryElection func(context.Context, int) (bool, error)
	calls       int
	isLeader    bool
	completed   chan int
	leaderRuns  int
}

func newFakeElector(tryElection func(context.Context, int) (bool, error)) *fakeElector {
	return &fakeElector{
		tryElection: tryElection,
		completed:   make(chan int, 32),
	}
}

func newSequenceElector(results ...electionResult) *fakeElector {
	return newFakeElector(func(_ context.Context, call int) (bool, error) {
		if call > len(results) {
			return results[len(results)-1].isLeader, results[len(results)-1].err
		}
		return results[call-1].isLeader, results[call-1].err
	})
}

func (f *fakeElector) TryElection(ctx context.Context) (bool, error) {
	f.mu.Lock()
	f.calls++
	call := f.calls
	f.mu.Unlock()

	isLeader, err := f.tryElection(ctx, call)
	if err != nil {
		isLeader = false
	}
	f.mu.Lock()
	f.isLeader = isLeader
	f.mu.Unlock()
	f.completed <- call
	return isLeader, err
}

func (f *fakeElector) TryRunAsLeader(fn func()) bool {
	f.mu.Lock()
	isLeader := f.isLeader
	if isLeader {
		f.leaderRuns++
	}
	f.mu.Unlock()
	if !isLeader {
		return false
	}
	fn()
	return true
}

func (f *fakeElector) leaderRunCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.leaderRuns
}

func (f *fakeElector) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type testLoopRun struct {
	cancel            context.CancelFunc
	controllerTicks   chan time.Time
	presenceTicks     chan time.Time
	electionProcessed chan struct{}
	returned          chan struct{}
}

func startTestLoop(t *testing.T, loop *Loop) *testLoopRun {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	electionProcessed := make(chan struct{}, 32)
	loop.onElectionProcessed = func() { electionProcessed <- struct{}{} }
	run := &testLoopRun{
		cancel:            cancel,
		controllerTicks:   make(chan time.Time),
		presenceTicks:     make(chan time.Time),
		electionProcessed: electionProcessed,
		returned:          make(chan struct{}),
	}
	go func() {
		loop.runLoop(ctx, run.controllerTicks, run.presenceTicks)
		close(run.returned)
	}()
	t.Cleanup(func() {
		cancel()
		waitSignal(t, run.returned, "loop goroutine leaked")
	})
	return run
}

// controllerTickAndWaitForElection waits for both the election result and the
// loop's scheduling decisions. The fake elector alone only signals the former.
func (r *testLoopRun) controllerTickAndWaitForElection(t *testing.T, elector *fakeElector, wantCall int) {
	t.Helper()
	r.controllerTick(t)
	waitElection(t, elector, wantCall)
	waitSignal(t, r.electionProcessed, "election result bookkeeping did not complete")
}

func (r *testLoopRun) controllerTick(t *testing.T) {
	t.Helper()
	sendTick(t, r.controllerTicks, "controller tick was not received")
}

func (r *testLoopRun) presenceTick(t *testing.T) {
	t.Helper()
	sendTick(t, r.presenceTicks, "presence tick was not received")
}

func (r *testLoopRun) stop(t *testing.T) {
	t.Helper()
	r.cancel()
	waitSignal(t, r.returned, "loop did not join workers")
}

func takeLeaderWorkRequest(leaderWork *leaderWork) bool {
	select {
	case <-leaderWork.requests:
		return true
	default:
		return false
	}
}

func newTestLoop(elector *fakeElector) *Loop {
	return &Loop{
		reconciliationExecutor: executorFunc(func(context.Context) {}),
		election:               elector,
		leaderTick:             leaderTickFunc(func(context.Context) {}),
		telemetry:              contextSpanStarter{},
		config:                 normalizeLoopConfig(nil),
		electionTimeout:        defaultElectionTimeout,
		leaderWorkTimeout:      defaultLeaderWorkTimeout,

		clusterLeaveElectionRequests: make(chan struct{}, 1),
	}
}

func waitElection(t *testing.T, elector *fakeElector, wantCall int) {
	t.Helper()
	if got := waitValue(t, elector.completed, "election did not complete"); got != wantCall {
		t.Fatalf("completed election call = %d; want %d", got, wantCall)
	}
}

func waitNames(t *testing.T, values <-chan string, want ...string) {
	t.Helper()
	remaining := make(map[string]bool, len(want))
	for _, value := range want {
		remaining[value] = true
	}
	for range want {
		delete(remaining, waitValue(t, values, "timed out waiting for worker event"))
	}
	if len(remaining) != 0 {
		t.Fatalf("missing worker events: %v", remaining)
	}
}

func waitSignal(t *testing.T, signal <-chan struct{}, failureMessage string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(time.Second):
		t.Fatal(failureMessage)
	}
}

func waitValue[T any](t *testing.T, values <-chan T, failureMessage string) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(time.Second):
		t.Fatal(failureMessage)
		var zero T
		return zero
	}
}

func assertNoSignal[T any](t *testing.T, signal <-chan T, failureMessage string) {
	t.Helper()
	select {
	case <-signal:
		t.Fatal(failureMessage)
	default:
	}
}

func sendTick(t *testing.T, ticks chan<- time.Time, failureMessage string) {
	t.Helper()
	select {
	case ticks <- time.Time{}:
	case <-time.After(time.Second):
		t.Fatal(failureMessage)
	}
}
