// Package metrics queries and represents the controller's telemetry metrics.
package metrics

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// MaxTimeSeriesRange and MaxDataPointsPerSeries bound time-series queries and responses.
const (
	MaxTimeSeriesRange = 7 * 24 * time.Hour

	MaxDataPointsPerSeries = 1000
)

// Backend queries time-series and point-in-time metrics.
type Backend interface {
	QueryTimeSeries(ctx context.Context, params TimeSeriesParams) (*TimeSeriesResult, error)
	QueryInstant(ctx context.Context, params InstantParams) (*InstantResult, error)
	Name() string
}

// TimeSeriesParams describes a time-series metrics query.
type TimeSeriesParams struct {
	NetworkID           uuid.UUID
	Metrics             []string
	From                time.Time
	To                  time.Time
	Step                time.Duration
	GroupBy             string
	Aggregation         string
	ServerIDs           []uuid.UUID
	ServerGroupIDs      []uuid.UUID
	PersistentServerIDs []uuid.UUID
	ServerTypes         []string
}

// InstantParams describes a point-in-time metrics query.
type InstantParams struct {
	NetworkID           uuid.UUID
	Metric              string
	GroupBy             string
	ServerIDs           []uuid.UUID
	ServerGroupIDs      []uuid.UUID
	PersistentServerIDs []uuid.UUID
	ServerTypes         []string
}

// TimeSeriesResult contains the series returned by a time-series query.
type TimeSeriesResult struct {
	Series []Series `json:"series"`
}

// InstantResult contains the samples returned by a point-in-time query.
type InstantResult struct {
	Samples []Sample `json:"samples"`
}

// Series contains the labeled data points for one metric.
type Series struct {
	Metric string            `json:"metric"`
	Labels map[string]string `json:"labels"`
	Points []DataPoint       `json:"points"`
}

// DataPoint is a metric value observed at a specific time.
type DataPoint struct {
	Timestamp time.Time `json:"timestamp"`
	Value     float64   `json:"value"`
}

// Sample is the latest labeled value for one metric.
type Sample struct {
	Metric    string            `json:"metric"`
	Labels    map[string]string `json:"labels"`
	Value     float64           `json:"value"`
	Timestamp time.Time         `json:"timestamp"`
}

// CalculateStep selects a query interval appropriate for the requested time range.
func CalculateStep(from, to time.Time) time.Duration {
	duration := to.Sub(from)

	switch {
	case duration <= time.Hour:
		return time.Minute
	case duration <= 6*time.Hour:
		return 5 * time.Minute
	case duration <= 24*time.Hour:
		return 15 * time.Minute
	case duration <= 7*24*time.Hour:
		return time.Hour
	default:
		return 24 * time.Hour
	}
}

// DefaultAggregation returns the aggregation used when a query does not specify one.
func DefaultAggregation() string {
	return "avg"
}

// ValidateTimeSeriesParams validates time series query parameters
// Returns an error if the parameters would result in an overly expensive query
func ValidateTimeSeriesParams(params TimeSeriesParams) error {
	duration := params.To.Sub(params.From)

	if duration <= 0 {
		return fmt.Errorf("invalid time range: 'to' must be after 'from'")
	}

	if duration > MaxTimeSeriesRange {
		return fmt.Errorf("time range exceeds maximum of %v", MaxTimeSeriesRange)
	}

	return nil
}
