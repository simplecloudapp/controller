package web

import (
	"net/url"

	"controller-v2/internal/metrics"

	"github.com/google/uuid"
)

type metricsQueryDecision struct {
	params   metrics.InstantParams
	cacheKey string
}

type metricsQueryValidationError struct {
	message string
}

func (e *metricsQueryValidationError) Error() string {
	return e.message
}

func buildMetricsQueryDecision(
	networkID string,
	query url.Values,
) (metricsQueryDecision, *metricsQueryValidationError) {
	networkUUID, err := uuid.Parse(networkID)
	if err != nil {
		return metricsQueryDecision{}, metricsQueryError("Invalid network ID format")
	}

	params, validationErr := buildMetricsQueryParams(networkUUID, query)
	if validationErr != nil {
		return metricsQueryDecision{}, validationErr
	}

	return metricsQueryDecision{
		params:   params,
		cacheKey: buildMetricsCacheKey("instant", networkID, sortedQueryString(query)),
	}, nil
}

func buildMetricsQueryParams(
	networkID uuid.UUID,
	query url.Values,
) (metrics.InstantParams, *metricsQueryValidationError) {
	metric := query.Get("metric")
	if metric == "" {
		return metrics.InstantParams{}, metricsQueryError("metric parameter is required")
	}

	groupBy := query.Get("group_by")
	if !metrics.IsValidGroupBy(groupBy) {
		return metrics.InstantParams{}, metricsQueryError("invalid group_by parameter")
	}

	params := metrics.InstantParams{
		NetworkID: networkID,
		Metric:    metric,
		GroupBy:   groupBy,
	}
	if validationErr := applyMetricsQueryFilters(&params, query); validationErr != nil {
		return metrics.InstantParams{}, validationErr
	}
	return params, nil
}

func applyMetricsQueryFilters(
	params *metrics.InstantParams,
	query url.Values,
) *metricsQueryValidationError {
	if serverIDs := query.Get("server_ids"); serverIDs != "" {
		ids, err := parseUUIDList(serverIDs)
		if err != nil {
			return metricsQueryError("Invalid server_ids format")
		}
		params.ServerIDs = ids
	}

	if groupIDs := query.Get("server_group_ids"); groupIDs != "" {
		ids, err := parseUUIDList(groupIDs)
		if err != nil {
			return metricsQueryError("Invalid server_group_ids format")
		}
		params.ServerGroupIDs = ids
	}

	if persistentIDs := query.Get("persistent_server_ids"); persistentIDs != "" {
		ids, err := parseUUIDList(persistentIDs)
		if err != nil {
			return metricsQueryError("Invalid persistent_server_ids format")
		}
		params.PersistentServerIDs = ids
	}

	if serverTypes := getCSVQueryParam(query, "server_type"); len(serverTypes) > 0 {
		params.ServerTypes = uppercaseStrings(serverTypes)
	}
	return nil
}

func metricsQueryError(message string) *metricsQueryValidationError {
	return &metricsQueryValidationError{message: message}
}
