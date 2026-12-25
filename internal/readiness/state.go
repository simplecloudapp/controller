// Package readiness decides whether this controller instance should receive
// traffic. Dependency checks run in the background; a probe only reads the
// latest decision, so it costs no I/O and answers even when the database pool
// is exhausted.
package readiness

import (
	"errors"
	"sort"
	"time"
)

var errNotCheckedYet = errors.New("not checked yet")

// Result is the outcome of one run of one dependency check.
type Result struct {
	CheckedAt time.Time
	Latency   time.Duration
	Err       error
}

// CheckStatus is the last result of one dependency check. Err is nil when
// the last run passed.
type CheckStatus struct {
	Name    string
	Latency time.Duration
	Err     error
}

// Report is the readiness decision at one instant.
type Report struct {
	Ready  bool
	Checks []CheckStatus
}

type checkState struct {
	last     Result
	lastPass time.Time
}

// State holds the check history needed for the readiness decision. The zero
// value is not usable; create it with NewState.
type State struct {
	tolerance time.Duration
	checks    map[string]checkState
}

// NewState tracks the named checks. A dependency counts as down only when it
// has not passed for longer than tolerance, so one slow or failed run does not
// take the instance out of service.
func NewState(tolerance time.Duration, names ...string) State {
	checks := make(map[string]checkState, len(names))
	for _, name := range names {
		checks[name] = checkState{last: Result{Err: errNotCheckedYet}}
	}
	return State{tolerance: tolerance, checks: checks}
}

// Record returns the state after one run of the named check. Unknown names are
// ignored.
func (s State) Record(name string, result Result) State {
	current, ok := s.checks[name]
	if !ok {
		return s
	}
	current.last = result
	if result.Err == nil {
		current.lastPass = result.CheckedAt
	}
	checks := make(map[string]checkState, len(s.checks))
	for key, value := range s.checks {
		checks[key] = value
	}
	checks[name] = current
	return State{tolerance: s.tolerance, checks: checks}
}

// Report decides readiness at now. The instance is ready only after every
// check has passed at least once, and stays ready until some check has gone
// without a pass for longer than the tolerance. Measuring from the last pass,
// not from the last failure, also turns the instance unready when the check
// loop itself stops reporting.
func (s State) Report(now time.Time) Report {
	report := Report{Ready: true, Checks: make([]CheckStatus, 0, len(s.checks))}
	for name, state := range s.checks {
		report.Checks = append(report.Checks, CheckStatus{
			Name:    name,
			Latency: state.last.Latency,
			Err:     state.last.Err,
		})
		if state.lastPass.IsZero() || now.Sub(state.lastPass) > s.tolerance {
			report.Ready = false
		}
	}
	sort.Slice(report.Checks, func(i, j int) bool {
		return report.Checks[i].Name < report.Checks[j].Name
	})
	return report
}
