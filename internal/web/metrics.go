package web

import (
	"controller-v2/internal/metrics"
	"controller-v2/internal/wideevent"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"
)

func buildMetricsCacheKey(prefix string, networkID string, queryString string) string {
	hash := sha256.Sum256([]byte(queryString))
	return fmt.Sprintf("metrics:%s:%s:%s", prefix, networkID, hex.EncodeToString(hash[:8]))
}

func sortedQueryString(query map[string][]string) string {
	keys := make([]string, 0, len(query))
	for k := range query {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var parts []string
	for _, k := range keys {
		for _, v := range query[k] {
			parts = append(parts, k+"="+v)
		}
	}
	return strings.Join(parts, "&")
}

// HandleMetricsQuery godoc
// @Summary Query current metric values
// @Description Get the latest values for a metric, optionally grouped by a label
// @Tags metrics
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param metric query string true "Metric name (e.g., server.player_count, server.cpu_usage_percent)"
// @Param group_by query string false "Label to group by (e.g., server_group_name, persistent_server_name)"
// @Param server_ids query string false "Comma-separated server IDs to filter"
// @Param server_group_ids query string false "Comma-separated server group IDs to filter"
// @Param persistent_server_ids query string false "Comma-separated persistent server IDs to filter"
// @Param server_type query string false "Comma-separated server group types to filter (e.g., SERVER, PROXY)"
// @Success 200 {object} metrics.InstantResult
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Failure 503 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID query_metrics
// @Router /v0/metrics/query [get]
func (s *HTTPNetworkScopedRequest) handleMetricsQuery(writer http.ResponseWriter, request *http.Request) {
	if s.metricsBackend == nil {
		respondWithError(writer, http.StatusServiceUnavailable, "Metrics service not available")
		return
	}

	decision, validationErr := buildMetricsQueryDecision(s.networkID, request.URL.Query())
	if validationErr != nil {
		respondWithError(writer, http.StatusBadRequest, validationErr.Error())
		return
	}
	params := decision.params
	cacheKey := decision.cacheKey

	event := wideevent.FromContext(request.Context())
	if event != nil {
		event.NetworkID = s.networkID
		event.Add(
			zap.String("metric", params.Metric),
			zap.String("group_by", params.GroupBy),
			zap.Any("server_ids", params.ServerIDs),
			zap.Any("server_group_ids", params.ServerGroupIDs),
			zap.Any("persistent_server_ids", params.PersistentServerIDs),
			zap.Strings("server_types", params.ServerTypes),
		)
	}

	if s.responseCache != nil {
		var cached metrics.InstantResult
		if err := s.responseCache.Get(request.Context(), cacheKey, &cached); err == nil {
			if event != nil {
				event.Add(zap.Bool("cache_hit", true))
			}
			writer.Header().Set("X-Cache", "HIT")
			respondWithJSON(writer, http.StatusOK, cached)
			return
		}
	}

	result, err := s.metricsBackend.QueryInstant(request.Context(), params)
	if err != nil {
		if event != nil {
			event.SetError("metrics_query", err.Error())
		}
		respondWithServiceError(writer, request, err, "Failed to query metrics")
		return
	}

	if event != nil {
		event.Add(zap.Bool("cache_hit", false))
	}

	if s.responseCache != nil {
		if cacheErr := s.responseCache.Set(request.Context(), cacheKey, result, 2*time.Second); cacheErr != nil {
			if event != nil {
				event.Add(zap.NamedError("cache_error", cacheErr))
			}
		}
	}

	writer.Header().Set("X-Cache", "MISS")
	respondWithJSON(writer, http.StatusOK, result)
}

// HandleMetricsQueryRange godoc
// @Summary Query metric time series
// @Description Get time-bucketed metric values for charts, optionally grouped by a label
// @Tags metrics
// @Produce json
// @Param X-Network-ID header string true "Network ID"
// @Param metrics query string true "Comma-separated metric names (e.g., server.cpu_usage_percent,server.memory_usage_mb)"
// @Param from query string true "Start timestamp in RFC3339 format (e.g., 2025-12-24T00:00:00Z)"
// @Param to query string true "End timestamp in RFC3339 format (e.g., 2025-12-24T12:00:00Z)"
// @Param step query string false "Aggregation interval (e.g., 5m, 1h). Auto-calculated if omitted"
// @Param group_by query string false "Label to group by (e.g., server_group_name, persistent_server_name)"
// @Param aggregation query string false "Aggregation function: avg (default), sum, max, min"
// @Param server_ids query string false "Comma-separated server IDs to filter"
// @Param server_group_ids query string false "Comma-separated server group IDs to filter"
// @Param persistent_server_ids query string false "Comma-separated persistent server IDs to filter"
// @Param server_type query string false "Comma-separated server group types to filter (e.g., SERVER, PROXY)"
// @Success 200 {object} metrics.TimeSeriesResult
// @Failure 400 {object} models.ErrorResponse
// @Failure 401 {object} models.ErrorResponse
// @Failure 500 {object} models.ErrorResponse
// @Failure 503 {object} models.ErrorResponse
// @Security BearerAuth
// @Security NetworkCredential
// @ID query_metrics_range
// @Router /v0/metrics/query_range [get]
func (s *HTTPNetworkScopedRequest) handleMetricsQueryRange(writer http.ResponseWriter, request *http.Request) {

	if s.metricsBackend == nil {
		respondWithError(writer, http.StatusServiceUnavailable, "Metrics service not available")
		return
	}

	decision, validationErr := buildMetricsQueryRangeDecision(s.networkID, request.URL.Query())
	if validationErr != nil {
		respondWithError(writer, http.StatusBadRequest, validationErr.Error())
		return
	}
	params := decision.params
	cacheKey := decision.cacheKey

	event := wideevent.FromContext(request.Context())
	if event != nil {
		event.NetworkID = s.networkID
		event.Add(
			zap.Strings("metrics", params.Metrics),
			zap.Time("from", params.From),
			zap.Time("to", params.To),
			zap.Duration("step", params.Step),
			zap.String("group_by", params.GroupBy),
			zap.String("aggregation", params.Aggregation),
			zap.Any("server_ids", params.ServerIDs),
			zap.Any("server_group_ids", params.ServerGroupIDs),
			zap.Any("persistent_server_ids", params.PersistentServerIDs),
			zap.Strings("server_types", params.ServerTypes),
		)
	}

	if s.responseCache != nil {
		var cached metrics.TimeSeriesResult
		if err := s.responseCache.Get(request.Context(), cacheKey, &cached); err == nil {
			if event != nil {
				event.Add(zap.Bool("cache_hit", true))
			}
			writer.Header().Set("X-Cache", "HIT")
			respondWithJSON(writer, http.StatusOK, cached)
			return
		}
	}

	result, err := s.metricsBackend.QueryTimeSeries(request.Context(), params)
	if err != nil {
		if event != nil {
			event.SetError("metrics_query", err.Error())
		}
		respondWithServiceError(writer, request, err, "Failed to query metrics")
		return
	}

	if event != nil {
		event.Add(zap.Bool("cache_hit", false))
	}

	if s.responseCache != nil {
		if cacheErr := s.responseCache.Set(request.Context(), cacheKey, result, 5*time.Second); cacheErr != nil {
			if event != nil {
				event.Add(zap.NamedError("cache_error", cacheErr))
			}
		}
	}

	writer.Header().Set("X-Cache", "MISS")
	respondWithJSON(writer, http.StatusOK, result)
}

func uppercaseStrings(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, strings.ToUpper(value))
	}
	return result
}
