package web

import (
	"fmt"
	"net/url"
	"time"

	"controller-v2/internal/metrics"

	"github.com/google/uuid"
)

type metricsQueryRangeDecision struct {
	params   metrics.TimeSeriesParams
	cacheKey string
}

type metricsQueryRangeValidationError struct {
	message string
}

func (e *metricsQueryRangeValidationError) Error() string {
	return e.message
}

func buildMetricsQueryRangeDecision(
	networkID string,
	query url.Values,
) (metricsQueryRangeDecision, *metricsQueryRangeValidationError) {
	networkUUID, err := uuid.Parse(networkID)
	if err != nil {
		return metricsQueryRangeDecision{}, metricsRangeValidationError("Invalid network ID format")
	}

	params, validationErr := buildMetricsQueryRangeParams(networkUUID, query)
	if validationErr != nil {
		return metricsQueryRangeDecision{}, validationErr
	}

	return metricsQueryRangeDecision{
		params:   params,
		cacheKey: buildMetricsCacheKey("range", networkID, sortedQueryString(query)),
	}, nil
}

func buildMetricsQueryRangeParams(
	networkID uuid.UUID,
	query url.Values,
) (metrics.TimeSeriesParams, *metricsQueryRangeValidationError) {
	metricsList, from, to, validationErr := parseMetricsQueryRangeRequired(query)
	if validationErr != nil {
		return metrics.TimeSeriesParams{}, validationErr
	}

	step, validationErr := parseMetricsQueryRangeStep(query.Get("step"))
	if validationErr != nil {
		return metrics.TimeSeriesParams{}, validationErr
	}

	groupBy := query.Get("group_by")
	if !metrics.IsValidGroupBy(groupBy) {
		return metrics.TimeSeriesParams{}, metricsRangeValidationError("invalid group_by parameter")
	}

	aggregation := query.Get("aggregation")
	if !metrics.IsValidAggregation(aggregation) {
		return metrics.TimeSeriesParams{}, metricsRangeValidationError("invalid aggregation parameter")
	}

	params := metrics.TimeSeriesParams{
		NetworkID:   networkID,
		Metrics:     metricsList,
		From:        from,
		To:          to,
		Step:        step,
		GroupBy:     groupBy,
		Aggregation: aggregation,
	}
	if validationErr := applyMetricsQueryRangeFilters(&params, query); validationErr != nil {
		return metrics.TimeSeriesParams{}, validationErr
	}
	return params, nil
}

func parseMetricsQueryRangeRequired(
	query url.Values,
) ([]string, time.Time, time.Time, *metricsQueryRangeValidationError) {
	metricsList := getCSVQueryParam(query, "metrics")
	if len(metricsList) == 0 {
		return nil, time.Time{}, time.Time{}, metricsRangeValidationError("metrics parameter is required")
	}

	fromStr := query.Get("from")
	if fromStr == "" {
		return nil, time.Time{}, time.Time{}, metricsRangeValidationError("from parameter is required")
	}
	from, err := time.Parse(time.RFC3339, fromStr)
	if err != nil {
		return nil, time.Time{}, time.Time{},
			metricsRangeValidationError("Invalid from timestamp format (use RFC3339)")
	}

	toStr := query.Get("to")
	if toStr == "" {
		return nil, time.Time{}, time.Time{}, metricsRangeValidationError("to parameter is required")
	}
	to, err := time.Parse(time.RFC3339, toStr)
	if err != nil {
		return nil, time.Time{}, time.Time{},
			metricsRangeValidationError("Invalid to timestamp format (use RFC3339)")
	}

	if to.Sub(from) > metrics.MaxTimeSeriesRange {
		return nil, time.Time{}, time.Time{}, metricsRangeValidationError(
			fmt.Sprintf("Time range exceeds maximum of %v", metrics.MaxTimeSeriesRange),
		)
	}
	return metricsList, from, to, nil
}

func parseMetricsQueryRangeStep(stepString string) (time.Duration, *metricsQueryRangeValidationError) {
	if stepString == "" {
		return 0, nil
	}
	step, err := time.ParseDuration(stepString)
	if err != nil {
		return 0, metricsRangeValidationError("Invalid step format (e.g., 5m, 1h)")
	}
	return step, nil
}

func applyMetricsQueryRangeFilters(
	params *metrics.TimeSeriesParams,
	query url.Values,
) *metricsQueryRangeValidationError {
	if serverIDs := query.Get("server_ids"); serverIDs != "" {
		ids, err := parseUUIDList(serverIDs)
		if err != nil {
			return metricsRangeValidationError("Invalid server_ids format")
		}
		params.ServerIDs = ids
	}

	if groupIDs := query.Get("server_group_ids"); groupIDs != "" {
		ids, err := parseUUIDList(groupIDs)
		if err != nil {
			return metricsRangeValidationError("Invalid server_group_ids format")
		}
		params.ServerGroupIDs = ids
	}

	if persistentIDs := query.Get("persistent_server_ids"); persistentIDs != "" {
		ids, err := parseUUIDList(persistentIDs)
		if err != nil {
			return metricsRangeValidationError("Invalid persistent_server_ids format")
		}
		params.PersistentServerIDs = ids
	}

	if serverTypes := getCSVQueryParam(query, "server_type"); len(serverTypes) > 0 {
		params.ServerTypes = uppercaseStrings(serverTypes)
	}
	return nil
}

func metricsRangeValidationError(message string) *metricsQueryRangeValidationError {
	return &metricsQueryRangeValidationError{message: message}
}
