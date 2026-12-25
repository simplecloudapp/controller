package app

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestWaitForShutdownCancelsLeavesThenDrainsAfterSignal(t *testing.T) {
	var calls []string
	signals := make(chan os.Signal)
	calls = append(calls, "signal")
	leaver := &fakeClusterLeaver{leave: func() error {
		calls = append(calls, "leave")
		return nil
	}}
	drainer := &fakeDrainer{drain: func() error {
		calls = append(calls, "drain")
		return nil
	}}
	returned := make(chan struct{})

	go func() {
		workDone := make(chan struct{})
		close(workDone)
		waitForShutdown(func() {
			calls = append(calls, "cancel")
		}, workDone, closedSignal(), leaver, drainer, signals)
		close(returned)
	}()

	select {
	case signals <- os.Interrupt:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not wait for a signal")
	}
	waitSignal(t, returned, "shutdown did not return after draining")

	want := []string{"signal", "cancel", "leave", "drain"}
	if strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v; want %v", calls, want)
	}
}

func TestWaitForShutdownLeavesAfterWorkStopsAndDrainsAfterHTTPFinishes(t *testing.T) {
	signals := make(chan os.Signal, 1)
	signals <- os.Interrupt
	workDone := make(chan struct{})
	httpDone := make(chan struct{})
	canceled := make(chan struct{})
	left := make(chan struct{})
	drained := make(chan struct{})
	returned := make(chan struct{})

	go func() {
		waitForShutdown(
			func() { close(canceled) },
			workDone,
			httpDone,
			&fakeClusterLeaver{leave: func() error {
				close(left)
				return nil
			}},
			&fakeDrainer{drain: func() error {
				close(drained)
				return nil
			}},
			signals,
		)
		close(returned)
	}()

	waitSignal(t, canceled, "shutdown did not cancel controller work")
	assertNoSignal(t, left, "left the cluster before the controller work stopped")
	assertNoSignal(t, drained, "NATS drained before the controller work stopped")
	close(workDone)
	waitSignal(t, left, "did not leave the cluster after the controller work stopped")
	assertNoSignal(t, drained, "NATS drained before HTTP requests finished")
	close(httpDone)
	waitSignal(t, drained, "NATS was not drained after HTTP requests finished")
	waitSignal(t, returned, "shutdown did not return after draining")
}

func TestWaitForShutdownReportsDrainError(t *testing.T) {
	appLogs.Reset()
	signals := make(chan os.Signal, 1)
	signals <- os.Interrupt
	drainErr := errors.New("drain failed")
	workDone := make(chan struct{})
	close(workDone)

	waitForShutdown(
		func() {},
		workDone,
		closedSignal(),
		&fakeClusterLeaver{leave: func() error { return nil }},
		&fakeDrainer{drain: func() error { return drainErr }},
		signals,
	)

	logOutput := appLogs.String()
	if !strings.Contains(logOutput, "Failed to drain NATS connection during shutdown") {
		t.Fatalf("shutdown log %q does not report drain failure", logOutput)
	}
	if !strings.Contains(logOutput, drainErr.Error()) {
		t.Fatalf("shutdown log %q does not include drain error", logOutput)
	}
}

func TestWaitForShutdownDrainsAfterLeavingTheClusterFails(t *testing.T) {
	appLogs.Reset()
	signals := make(chan os.Signal, 1)
	signals <- os.Interrupt
	leaveErr := errors.New("leave failed")
	workDone := make(chan struct{})
	close(workDone)
	drained := false

	waitForShutdown(
		func() {},
		workDone,
		closedSignal(),
		&fakeClusterLeaver{leave: func() error { return leaveErr }},
		&fakeDrainer{drain: func() error {
			drained = true
			return nil
		}},
		signals,
	)

	if !drained {
		t.Fatal("NATS was not drained after leaving the cluster failed")
	}
	logOutput := appLogs.String()
	if !strings.Contains(logOutput, "Failed to leave the cluster during shutdown") {
		t.Fatalf("shutdown log %q does not report the failed leave", logOutput)
	}
	if !strings.Contains(logOutput, leaveErr.Error()) {
		t.Fatalf("shutdown log %q does not include the leave error", logOutput)
	}
}

func closedSignal() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

type fakeClusterLeaver struct {
	leave func() error
}

func (f *fakeClusterLeaver) LeaveCluster(context.Context) error { return f.leave() }

type fakeDrainer struct {
	drain func() error
}

func (f *fakeDrainer) Drain() error { return f.drain() }
