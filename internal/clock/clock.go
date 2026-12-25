// Package clock provides production and deterministic clocks.
package clock

import "time"

// System reports the current system time.
type System struct{}

// Now returns the current system time.
func (System) Now() time.Time {
	return time.Now()
}

// Fixed always reports one instant.
type Fixed struct {
	instant time.Time
}

// NewFixed creates a clock fixed at instant.
func NewFixed(instant time.Time) Fixed {
	return Fixed{instant: instant}
}

// Now returns the fixed instant.
func (f Fixed) Now() time.Time {
	return f.instant
}
