package readiness

import (
	"context"
	"testing"
	"time"
)

var (
	start         = time.Date(2026, 11, 8, 18, 11, 0, 0, time.UTC)
	testTolerance = 15 * time.Second
	passAt        = func(at time.Time) Result { return Result{CheckedAt: at} }
	failAt        = func(at time.Time) Result { return Result{CheckedAt: at, Err: context.DeadlineExceeded} }
	step          = 2 * time.Second
)

func TestNotReadyUntilEveryCheckPassedOnce(t *testing.T) {
	state := NewState(testTolerance, "postgres", "nats")
	if state.Report(start).Ready {
		t.Fatal("ready before any check ran")
	}

	state = state.Record("postgres", passAt(start))
	state = state.Record("nats", failAt(start))
	if state.Report(start).Ready {
		t.Fatal("ready although nats never passed")
	}

	state = state.Record("nats", passAt(start.Add(step)))
	if !state.Report(start.Add(step)).Ready {
		t.Fatal("not ready after every check passed")
	}
}

func TestStaysReadyThroughAFailureShorterThanTheTolerance(t *testing.T) {
	state := NewState(testTolerance, "postgres").Record("postgres", passAt(start))

	for at := start.Add(step); at.Sub(start) <= testTolerance; at = at.Add(step) {
		state = state.Record("postgres", failAt(at))
		report := state.Report(at)
		if !report.Ready {
			t.Fatalf("unready %s after the last pass", at.Sub(start))
		}
		if report.Checks[0].Err == nil {
			t.Fatalf("report hides the failed run: %+v", report.Checks[0])
		}
	}
}

func TestTurnsUnreadyAfterTheToleranceAndRecovers(t *testing.T) {
	state := NewState(testTolerance, "postgres").Record("postgres", passAt(start))
	beyond := start.Add(testTolerance + time.Millisecond)

	state = state.Record("postgres", failAt(beyond))
	if state.Report(beyond).Ready {
		t.Fatal("still ready after failing longer than the tolerance")
	}

	recovered := beyond.Add(step)
	state = state.Record("postgres", passAt(recovered))
	if !state.Report(recovered).Ready {
		t.Fatal("not ready after the check passed again")
	}
}

func TestTurnsUnreadyWhenChecksStopReporting(t *testing.T) {
	state := NewState(testTolerance, "postgres").Record("postgres", passAt(start))

	if state.Report(start.Add(testTolerance + time.Second)).Ready {
		t.Fatal("ready on a result older than the tolerance")
	}
}
