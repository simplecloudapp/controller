//go:build integration

package web

import (
	"errors"
	"time"

	"controller-v2/internal/cache"
	"controller-v2/internal/metrics"

	"github.com/google/uuid"
)

const (
	metricsRangeFrom = "2032-06-07T08:00:00Z"
	metricsRangeTo   = "2032-06-07T10:00:00Z"

	metricsRangeServerAID     = "25000000-0000-0000-0000-000000000011"
	metricsRangeServerBID     = "25000000-0000-0000-0000-000000000012"
	metricsRangeGroupAID      = "35000000-0000-0000-0000-000000000011"
	metricsRangePersistentAID = "45000000-0000-0000-0000-000000000011"

	metricsRangeCacheKeyBase       = "metrics:range:15000000-0000-0000-0000-000000000011:d69e54089fa9f868"
	metricsRangeCacheKeyMultiple   = "metrics:range:15000000-0000-0000-0000-000000000011:7fcb4330026417c5"
	metricsRangeCacheKeyAll        = "metrics:range:15000000-0000-0000-0000-000000000011:e13e20fae29aaa7b"
	metricsRangeCacheKeyDuplicates = "metrics:range:15000000-0000-0000-0000-000000000011:3326d8f26e0311ce"
	metricsRangeCacheKeyStepZero   = "metrics:range:15000000-0000-0000-0000-000000000011:10a941d4fc9cd9d0"
	metricsRangeCacheKeyStepNeg    = "metrics:range:15000000-0000-0000-0000-000000000011:e91ca14ed079634f"
	metricsRangeCacheKeyMax        = "metrics:range:15000000-0000-0000-0000-000000000011:2fbdb8d3b41c41cd"
	metricsRangeCacheKeyReversed   = "metrics:range:15000000-0000-0000-0000-000000000011:88db5773cebf8678"
	metricsRangeCacheKeyEqual      = "metrics:range:15000000-0000-0000-0000-000000000011:e7cc7fd4a1dea729"
)

func metricsQueryRangeScenarios() []metricsQueryRangeScenario {
	var scenarios []metricsQueryRangeScenario
	scenarios = append(scenarios, metricsRangeHappyScenarios()...)
	scenarios = append(scenarios, metricsRangeDurationScenarios()...)
	scenarios = append(scenarios, metricsRangeInputValidationScenarios()...)
	scenarios = append(scenarios, metricsRangeBackendCacheScenarios()...)
	scenarios = append(scenarios, metricsRangeAuthScenarios()...)
	for index := range scenarios {
		scenarios[index].want = metricsQueryRangeContractExpectation(scenarios[index])
	}
	return scenarios
}

func metricsRangeHappyScenarios() []metricsQueryRangeScenario {
	return []metricsQueryRangeScenario{
		successfulMetricsRangeScenario(
			"happy_single_metric_all_optional_absent",
			metricsRangeBaseQuery(),
			metricsRangeSingleResult(),
			metricsRangeParams(),
			metricsRangeCacheKeyBase,
		),
		successfulMetricsRangeScenario(
			"happy_multiple_metrics_grouped_order",
			"metrics=server.cpu_usage_percent,server.memory_usage_mb&from="+metricsRangeFrom+
				"&to="+metricsRangeTo+"&group_by=server_group_name",
			metricsRangeGroupedResult(),
			metricsRangeParamsWith(func(params *metrics.TimeSeriesParams) {
				params.Metrics = []string{"server.cpu_usage_percent", "server.memory_usage_mb"}
				params.GroupBy = "server_group_name"
			}),
			metricsRangeCacheKeyMultiple,
		),
		successfulMetricsRangeScenario(
			"all_optional_fields_present",
			"metrics=server.cpu_usage_percent,server.memory_usage_mb&from="+metricsRangeFrom+
				"&to="+metricsRangeTo+"&step=5m&group_by=server_group_name&aggregation=SUM"+
				"&server_ids="+metricsRangeServerAID+","+metricsRangeServerBID+
				"&server_group_ids="+metricsRangeGroupAID+
				"&persistent_server_ids="+metricsRangePersistentAID+
				"&server_type=server,proxy",
			metricsRangeGroupedResult(),
			metricsRangeAllOptionalParams(),
			metricsRangeCacheKeyAll,
		),
		successfulMetricsRangeScenario(
			"csv_whitespace_and_duplicates",
			"metrics=server.cpu_usage_percent,%20server.memory_usage_mb%20,server.cpu_usage_percent"+
				"&from="+metricsRangeFrom+"&to="+metricsRangeTo+
				"&server_ids="+metricsRangeServerAID+",%20"+metricsRangeServerAID+
				"&server_group_ids="+metricsRangeGroupAID+",%20"+metricsRangeGroupAID+
				"&persistent_server_ids="+metricsRangePersistentAID+",%20"+metricsRangePersistentAID+
				"&server_type=server,%20proxy%20,server",
			metricsRangeGroupedResult(),
			metricsRangeDuplicateParams(),
			metricsRangeCacheKeyDuplicates,
		),
	}
}

func metricsRangeDurationScenarios() []metricsQueryRangeScenario {
	baseQuery := metricsRangeBaseQuery()
	return []metricsQueryRangeScenario{
		successfulMetricsRangeScenario(
			"step_zero_is_forwarded", baseQuery+"&step=0s",
			metricsRangeSingleResult(), metricsRangeParams(), metricsRangeCacheKeyStepZero,
		),
		successfulMetricsRangeScenario(
			"step_negative_is_forwarded", baseQuery+"&step=-1m",
			metricsRangeSingleResult(),
			metricsRangeParamsWith(func(params *metrics.TimeSeriesParams) {
				params.Step = -time.Minute
			}),
			metricsRangeCacheKeyStepNeg,
		),
		successfulMetricsRangeScenario(
			"maximum_range_is_accepted",
			"metrics=server.player_count&from="+metricsRangeFrom+"&to=2032-06-14T08:00:00Z",
			metricsRangeSingleResult(),
			metricsRangeParamsWith(func(params *metrics.TimeSeriesParams) {
				params.To = time.Date(2032, time.June, 14, 8, 0, 0, 0, time.UTC)
			}),
			metricsRangeCacheKeyMax,
		),
		failedMetricsRangeScenario("step_format_invalid", baseQuery+"&step=five-minutes"),
		failedMetricsRangeScenario(
			"range_exceeds_maximum",
			"metrics=server.player_count&from="+metricsRangeFrom+"&to=2032-06-14T08:00:01Z",
		),
	}
}

func metricsRangeInputValidationScenarios() []metricsQueryRangeScenario {
	baseQuery := metricsRangeBaseQuery()
	return []metricsQueryRangeScenario{
		failedMetricsRangeScenario("metrics_required_absent", "from="+metricsRangeFrom+"&to="+metricsRangeTo),
		failedMetricsRangeScenario(
			"metrics_required_blank",
			"metrics=%20,%20&from="+metricsRangeFrom+"&to="+metricsRangeTo,
		),
		failedMetricsRangeScenario("from_required", "metrics=server.player_count&to="+metricsRangeTo),
		failedMetricsRangeScenario("to_required", "metrics=server.player_count&from="+metricsRangeFrom),
		failedMetricsRangeScenario(
			"from_timestamp_invalid",
			"metrics=server.player_count&from=not-a-time&to="+metricsRangeTo,
		),
		failedMetricsRangeScenario(
			"to_timestamp_invalid",
			"metrics=server.player_count&from="+metricsRangeFrom+"&to=not-a-time",
		),
		backendValidationScenario(
			"range_reversed_reaches_backend",
			"metrics=server.player_count&from="+metricsRangeTo+"&to="+metricsRangeFrom,
			metricsRangeParamsWith(func(params *metrics.TimeSeriesParams) {
				params.From, params.To = params.To, params.From
			}),
			metricsRangeCacheKeyReversed,
		),
		backendValidationScenario(
			"range_equal_reaches_backend",
			"metrics=server.player_count&from="+metricsRangeFrom+"&to="+metricsRangeFrom,
			metricsRangeParamsWith(func(params *metrics.TimeSeriesParams) {
				params.To = params.From
			}),
			metricsRangeCacheKeyEqual,
		),
		failedMetricsRangeScenario("group_by_invalid", baseQuery+"&group_by=unknown"),
		failedMetricsRangeScenario("aggregation_invalid", baseQuery+"&aggregation=median"),
		failedMetricsRangeScenario("server_ids_invalid", baseQuery+"&server_ids=not-a-uuid"),
		failedMetricsRangeScenario(
			"server_group_ids_invalid",
			baseQuery+"&server_group_ids=not-a-uuid",
		),
		failedMetricsRangeScenario(
			"persistent_server_ids_invalid",
			baseQuery+"&persistent_server_ids=not-a-uuid",
		),
	}
}

func metricsRangeBackendCacheScenarios() []metricsQueryRangeScenario {
	return []metricsQueryRangeScenario{
		{
			name:               "backend_unavailable",
			query:              metricsRangeBaseQuery(),
			backendUnavailable: true,
		},
		{
			name:             "backend_error",
			query:            metricsRangeBaseQuery(),
			backendErr:       errors.New("clickhouse query unavailable"),
			wantParams:       metricsRangeParams(),
			wantCacheKey:     metricsRangeCacheKeyBase,
			wantBackendCalls: 1,
			wantCacheGets:    1,
		},
		{
			name:             "cache_hit",
			query:            metricsRangeBaseQuery(),
			cacheHit:         metricsRangeCachedResult(),
			wantCacheKey:     metricsRangeCacheKeyBase,
			wantCacheGets:    1,
			wantBackendCalls: 0,
		},
		{
			name:             "cache_write_failure_is_ignored",
			query:            metricsRangeBaseQuery(),
			cacheSetErr:      errors.New("cache write unavailable"),
			wantParams:       metricsRangeParams(),
			wantCacheKey:     metricsRangeCacheKeyBase,
			wantBackendCalls: 1,
			wantCacheGets:    1,
			wantCacheSets:    1,
		},
	}
}

func metricsRangeAuthScenarios() []metricsQueryRangeScenario {
	baseQuery := metricsRangeBaseQuery()
	return []metricsQueryRangeScenario{
		{
			name:              "network_header_required",
			query:             baseQuery,
			password:          metricsRangePasswordA,
			omitNetworkHeader: true,
		},
		{
			name:           "credential_required",
			query:          baseQuery,
			networkID:      metricsRangeNetworkAID,
			omitCredential: true,
		},
		{
			name:           "malformed_bearer_authorization",
			query:          baseQuery,
			networkID:      metricsRangeNetworkAID,
			authorization:  "Bearer not-a-jwt",
			omitCredential: true,
		},
		{
			name:      "wrong_password",
			query:     baseQuery,
			networkID: metricsRangeNetworkAID,
			password:  "wrong-password",
		},
		{
			name:      "cross_network_password",
			query:     baseQuery,
			networkID: metricsRangeNetworkAID,
			password:  metricsRangePasswordB,
		},
		{
			name:      "nonexistent_network",
			query:     baseQuery,
			networkID: "15000000-0000-0000-0000-000000000099",
			password:  metricsRangePasswordA,
		},
		{
			name:      "malformed_network_id",
			query:     baseQuery,
			networkID: "not-a-network-uuid",
			password:  metricsRangePasswordA,
		},
	}
}

func metricsRangeBaseQuery() string {
	return "metrics=server.player_count&from=" + metricsRangeFrom + "&to=" + metricsRangeTo
}

func metricsRangeAllOptionalParams() *metrics.TimeSeriesParams {
	params := metricsRangeParams()
	params.Metrics = []string{"server.cpu_usage_percent", "server.memory_usage_mb"}
	params.Step = 5 * time.Minute
	params.GroupBy = "server_group_name"
	params.Aggregation = "SUM"
	params.ServerIDs = []uuid.UUID{
		uuid.MustParse(metricsRangeServerAID),
		uuid.MustParse(metricsRangeServerBID),
	}
	params.ServerGroupIDs = []uuid.UUID{uuid.MustParse(metricsRangeGroupAID)}
	params.PersistentServerIDs = []uuid.UUID{uuid.MustParse(metricsRangePersistentAID)}
	params.ServerTypes = []string{"SERVER", "PROXY"}
	return params
}

func metricsRangeDuplicateParams() *metrics.TimeSeriesParams {
	params := metricsRangeParams()
	params.Metrics = []string{
		"server.cpu_usage_percent",
		"server.memory_usage_mb",
		"server.cpu_usage_percent",
	}
	serverID := uuid.MustParse(metricsRangeServerAID)
	groupID := uuid.MustParse(metricsRangeGroupAID)
	persistentID := uuid.MustParse(metricsRangePersistentAID)
	params.ServerIDs = []uuid.UUID{serverID, serverID}
	params.ServerGroupIDs = []uuid.UUID{groupID, groupID}
	params.PersistentServerIDs = []uuid.UUID{persistentID, persistentID}
	params.ServerTypes = []string{"SERVER", "PROXY", "SERVER"}
	return params
}

func successfulMetricsRangeScenario(
	name string,
	query string,
	result *metrics.TimeSeriesResult,
	params *metrics.TimeSeriesParams,
	cacheKey string,
) metricsQueryRangeScenario {
	return metricsQueryRangeScenario{
		name:             name,
		query:            query,
		backendResult:    result,
		wantParams:       params,
		wantCacheKey:     cacheKey,
		wantBackendCalls: 1,
		wantCacheGets:    1,
		wantCacheSets:    1,
	}
}

func failedMetricsRangeScenario(name string, query string) metricsQueryRangeScenario {
	return metricsQueryRangeScenario{name: name, query: query}
}

func backendValidationScenario(
	name string,
	query string,
	params *metrics.TimeSeriesParams,
	cacheKey string,
) metricsQueryRangeScenario {
	return metricsQueryRangeScenario{
		name:             name,
		query:            query,
		wantParams:       params,
		wantCacheKey:     cacheKey,
		wantBackendCalls: 1,
		wantCacheGets:    1,
	}
}

func metricsRangeParams() *metrics.TimeSeriesParams {
	return metricsRangeParamsWith(nil)
}

func metricsRangeParamsWith(update func(*metrics.TimeSeriesParams)) *metrics.TimeSeriesParams {
	params := &metrics.TimeSeriesParams{
		NetworkID: uuid.MustParse(metricsRangeNetworkAID),
		Metrics:   []string{"server.player_count"},
		From:      time.Date(2032, time.June, 7, 8, 0, 0, 0, time.UTC),
		To:        time.Date(2032, time.June, 7, 10, 0, 0, 0, time.UTC),
	}
	if update != nil {
		update(params)
	}
	return params
}

func metricsRangeSingleResult() *metrics.TimeSeriesResult {
	return &metrics.TimeSeriesResult{Series: []metrics.Series{{
		Metric: "server.player_count",
		Labels: map[string]string{},
		Points: []metrics.DataPoint{
			{Timestamp: time.Date(2032, time.June, 7, 8, 0, 0, 0, time.UTC), Value: 3},
			{Timestamp: time.Date(2032, time.June, 7, 8, 5, 0, 0, time.UTC), Value: 7},
		},
	}}}
}

func metricsRangeGroupedResult() *metrics.TimeSeriesResult {
	point := func(hour, minute int, value float64) metrics.DataPoint {
		return metrics.DataPoint{
			Timestamp: time.Date(2032, time.June, 7, hour, minute, 0, 0, time.UTC),
			Value:     value,
		}
	}
	return &metrics.TimeSeriesResult{Series: []metrics.Series{
		{
			Metric: "server.cpu_usage_percent",
			Labels: map[string]string{"server_group_name": "alpha", "server_type": "SERVER"},
			Points: []metrics.DataPoint{point(8, 0, 11.5), point(8, 5, 12.5)},
		},
		{
			Metric: "server.cpu_usage_percent",
			Labels: map[string]string{"server_group_name": "bravo", "server_type": "PROXY"},
			Points: []metrics.DataPoint{point(8, 0, 21.5), point(8, 5, 22.5)},
		},
		{
			Metric: "server.memory_usage_mb",
			Labels: map[string]string{"server_group_name": "alpha", "server_type": "SERVER"},
			Points: []metrics.DataPoint{point(8, 0, 512), point(8, 5, 640)},
		},
		{
			Metric: "server.memory_usage_mb",
			Labels: map[string]string{"server_group_name": "bravo", "server_type": "PROXY"},
			Points: []metrics.DataPoint{point(8, 0, 768), point(8, 5, 896)},
		},
	}}
}

func metricsRangeCachedResult() *metrics.TimeSeriesResult {
	return &metrics.TimeSeriesResult{Series: []metrics.Series{{
		Metric: "server.player_count",
		Labels: map[string]string{"source": "cache"},
		Points: []metrics.DataPoint{{
			Timestamp: time.Date(2032, time.June, 7, 9, 0, 0, 0, time.UTC),
			Value:     99,
		}},
	}}}
}

var _ cache.Store = (*metricsRangeCache)(nil)
var _ metrics.Backend = (*metricsRangeBackend)(nil)
