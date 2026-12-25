package web

import (
	"net/url"
	"testing"
	"time"

	"controller-v2/internal/metrics"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	queryRangeCoreNetworkID          = "15000000-0000-0000-0000-000000000011"
	queryRangeCoreFrom               = "2032-06-07T08:00:00Z"
	queryRangeCoreTo                 = "2032-06-07T10:00:00Z"
	queryRangeCoreServerAID          = "25000000-0000-0000-0000-000000000011"
	queryRangeCoreServerBID          = "25000000-0000-0000-0000-000000000012"
	queryRangeCoreGroupID            = "35000000-0000-0000-0000-000000000011"
	queryRangeCorePersistentID       = "45000000-0000-0000-0000-000000000011"
	queryRangeCoreCacheKeyBase       = "metrics:range:15000000-0000-0000-0000-000000000011:d69e54089fa9f868"
	queryRangeCoreCacheKeyMultiple   = "metrics:range:15000000-0000-0000-0000-000000000011:7fcb4330026417c5"
	queryRangeCoreCacheKeyAll        = "metrics:range:15000000-0000-0000-0000-000000000011:e13e20fae29aaa7b"
	queryRangeCoreCacheKeyDuplicates = "metrics:range:15000000-0000-0000-0000-000000000011:3326d8f26e0311ce"
	queryRangeCoreCacheKeyStepZero   = "metrics:range:15000000-0000-0000-0000-000000000011:10a941d4fc9cd9d0"
	queryRangeCoreCacheKeyStepNeg    = "metrics:range:15000000-0000-0000-0000-000000000011:e91ca14ed079634f"
	queryRangeCoreCacheKeyMax        = "metrics:range:15000000-0000-0000-0000-000000000011:2fbdb8d3b41c41cd"
	queryRangeCoreCacheKeyReversed   = "metrics:range:15000000-0000-0000-0000-000000000011:88db5773cebf8678"
	queryRangeCoreCacheKeyEqual      = "metrics:range:15000000-0000-0000-0000-000000000011:e7cc7fd4a1dea729"
)

type queryRangeCoreDecisionTest struct {
	name       string
	rawQuery   string
	updateWant func(*metrics.TimeSeriesParams)
	wantKey    string
}

var queryRangeCoreDecisionTests = []queryRangeCoreDecisionTest{
	{
		name:     "all optional fields absent",
		rawQuery: queryRangeCoreBaseQuery(),
		wantKey:  queryRangeCoreCacheKeyBase,
	},
	{
		name: "multiple metrics preserve order and grouping",
		rawQuery: "metrics=server.cpu_usage_percent,server.memory_usage_mb&from=" + queryRangeCoreFrom +
			"&to=" + queryRangeCoreTo + "&group_by=server_group_name",
		updateWant: func(params *metrics.TimeSeriesParams) {
			params.Metrics = []string{"server.cpu_usage_percent", "server.memory_usage_mb"}
			params.GroupBy = "server_group_name"
		},
		wantKey: queryRangeCoreCacheKeyMultiple,
	},
	{
		name: "all optional fields are converted",
		rawQuery: "metrics=server.cpu_usage_percent,server.memory_usage_mb&from=" + queryRangeCoreFrom +
			"&to=" + queryRangeCoreTo + "&step=5m&group_by=server_group_name&aggregation=SUM" +
			"&server_ids=" + queryRangeCoreServerAID + "," + queryRangeCoreServerBID +
			"&server_group_ids=" + queryRangeCoreGroupID +
			"&persistent_server_ids=" + queryRangeCorePersistentID +
			"&server_type=server,proxy",
		updateWant: applyQueryRangeCoreAllOptional,
		wantKey:    queryRangeCoreCacheKeyAll,
	},
	{
		name: "CSV whitespace is trimmed and duplicates are preserved",
		rawQuery: "metrics=server.cpu_usage_percent,%20server.memory_usage_mb%20,server.cpu_usage_percent" +
			"&from=" + queryRangeCoreFrom + "&to=" + queryRangeCoreTo +
			"&server_ids=" + queryRangeCoreServerAID + ",%20" + queryRangeCoreServerAID +
			"&server_group_ids=" + queryRangeCoreGroupID + ",%20" + queryRangeCoreGroupID +
			"&persistent_server_ids=" + queryRangeCorePersistentID + ",%20" + queryRangeCorePersistentID +
			"&server_type=server,%20proxy%20,server",
		updateWant: applyQueryRangeCoreDuplicates,
		wantKey:    queryRangeCoreCacheKeyDuplicates,
	},
	{
		name:     "negative step is forwarded",
		rawQuery: queryRangeCoreBaseQuery() + "&step=-1m",
		updateWant: func(params *metrics.TimeSeriesParams) {
			params.Step = -time.Minute
		},
		wantKey: queryRangeCoreCacheKeyStepNeg,
	},
	{
		name:     "maximum range is accepted",
		rawQuery: "metrics=server.player_count&from=" + queryRangeCoreFrom + "&to=2032-06-14T08:00:00Z",
		updateWant: func(params *metrics.TimeSeriesParams) {
			params.To = time.Date(2032, time.June, 14, 8, 0, 0, 0, time.UTC)
		},
		wantKey: queryRangeCoreCacheKeyMax,
	},
	{
		name:     "reversed range is forwarded",
		rawQuery: "metrics=server.player_count&from=" + queryRangeCoreTo + "&to=" + queryRangeCoreFrom,
		updateWant: func(params *metrics.TimeSeriesParams) {
			params.From, params.To = params.To, params.From
		},
		wantKey: queryRangeCoreCacheKeyReversed,
	},
	{
		name:     "equal range is forwarded",
		rawQuery: "metrics=server.player_count&from=" + queryRangeCoreFrom + "&to=" + queryRangeCoreFrom,
		updateWant: func(params *metrics.TimeSeriesParams) {
			params.To = params.From
		},
		wantKey: queryRangeCoreCacheKeyEqual,
	},
}

func TestBuildMetricsQueryRangeDecision(t *testing.T) {
	for _, test := range queryRangeCoreDecisionTests {
		t.Run(test.name, func(t *testing.T) {
			query := parseQueryRangeCoreQuery(t, test.rawQuery)
			got, validationErr := buildMetricsQueryRangeDecision(queryRangeCoreNetworkID, query)
			require.Nil(t, validationErr, "valid query should produce no validation error")

			wantParams := queryRangeCoreParams()
			if test.updateWant != nil {
				test.updateWant(&wantParams)
			}
			assert.Equal(t, wantParams, got.params, "core should construct the exact backend parameters")
			assert.Equal(t, test.wantKey, got.cacheKey, "core should construct the exact cache key")
		})
	}
}

func TestBuildMetricsQueryRangeDecisionDistinguishesAbsentAndExplicitZeroStep(t *testing.T) {
	absent, absentErr := buildMetricsQueryRangeDecision(
		queryRangeCoreNetworkID,
		parseQueryRangeCoreQuery(t, queryRangeCoreBaseQuery()),
	)
	explicit, explicitErr := buildMetricsQueryRangeDecision(
		queryRangeCoreNetworkID,
		parseQueryRangeCoreQuery(t, queryRangeCoreBaseQuery()+"&step=0s"),
	)

	require.Nil(t, absentErr, "absent step should be valid")
	require.Nil(t, explicitErr, "explicit zero step should be valid")
	assert.Equal(t, absent.params, explicit.params, "absent and zero step should reach the backend identically")
	assert.Equal(t, queryRangeCoreCacheKeyBase, absent.cacheKey, "absent step key should match the contract")
	assert.Equal(t, queryRangeCoreCacheKeyStepZero, explicit.cacheKey, "zero step key should match the contract")
	assert.NotEqual(t, absent.cacheKey, explicit.cacheKey, "raw parameter presence should remain cache-significant")
}

func TestBuildMetricsQueryRangeDecisionUsesFirstRepeatedValueAndKeysAllValues(t *testing.T) {
	firstQuery := parseQueryRangeCoreQuery(
		t,
		queryRangeCoreBaseQuery()+"&metrics=server.cpu_usage_percent",
	)
	secondQuery := parseQueryRangeCoreQuery(
		t,
		queryRangeCoreBaseQuery()+"&metrics=server.memory_usage_mb",
	)

	first, firstErr := buildMetricsQueryRangeDecision(queryRangeCoreNetworkID, firstQuery)
	second, secondErr := buildMetricsQueryRangeDecision(queryRangeCoreNetworkID, secondQuery)

	require.Nil(t, firstErr, "first repeated metrics query should be valid")
	require.Nil(t, secondErr, "second repeated metrics query should be valid")
	assert.Equal(t, []string{"server.player_count"}, first.params.Metrics, "only the first metrics value should be parsed")
	assert.Equal(t, first.params, second.params, "later repeated values should not change backend parameters")
	assert.NotEqual(t, first.cacheKey, second.cacheKey, "all repeated values should remain cache-significant")
}

func TestBuildMetricsQueryRangeDecisionAcceptsBlankUUIDFiltersAsEmptyLists(t *testing.T) {
	query := parseQueryRangeCoreQuery(
		t,
		queryRangeCoreBaseQuery()+
			"&server_ids=%20&server_group_ids=%20&persistent_server_ids=%20",
	)

	decision, validationErr := buildMetricsQueryRangeDecision(queryRangeCoreNetworkID, query)

	require.Nil(t, validationErr, "blank UUID filter lists should remain accepted")
	assert.NotNil(t, decision.params.ServerIDs, "blank server IDs should produce a present empty list")
	assert.Empty(t, decision.params.ServerIDs, "blank server IDs should contain no values")
	assert.NotNil(t, decision.params.ServerGroupIDs, "blank group IDs should produce a present empty list")
	assert.Empty(t, decision.params.ServerGroupIDs, "blank group IDs should contain no values")
	assert.NotNil(t, decision.params.PersistentServerIDs, "blank persistent IDs should produce a present empty list")
	assert.Empty(t, decision.params.PersistentServerIDs, "blank persistent IDs should contain no values")
	assert.NotEmpty(t, decision.cacheKey, "accepted query should receive a cache key")
}

func queryRangeCoreBaseQuery() string {
	return "metrics=server.player_count&from=" + queryRangeCoreFrom + "&to=" + queryRangeCoreTo
}

func queryRangeCoreParams() metrics.TimeSeriesParams {
	return metrics.TimeSeriesParams{
		NetworkID: uuid.MustParse(queryRangeCoreNetworkID),
		Metrics:   []string{"server.player_count"},
		From:      time.Date(2032, time.June, 7, 8, 0, 0, 0, time.UTC),
		To:        time.Date(2032, time.June, 7, 10, 0, 0, 0, time.UTC),
	}
}

func applyQueryRangeCoreAllOptional(params *metrics.TimeSeriesParams) {
	params.Metrics = []string{"server.cpu_usage_percent", "server.memory_usage_mb"}
	params.Step = 5 * time.Minute
	params.GroupBy = "server_group_name"
	params.Aggregation = "SUM"
	params.ServerIDs = []uuid.UUID{
		uuid.MustParse(queryRangeCoreServerAID),
		uuid.MustParse(queryRangeCoreServerBID),
	}
	params.ServerGroupIDs = []uuid.UUID{uuid.MustParse(queryRangeCoreGroupID)}
	params.PersistentServerIDs = []uuid.UUID{uuid.MustParse(queryRangeCorePersistentID)}
	params.ServerTypes = []string{"SERVER", "PROXY"}
}

func applyQueryRangeCoreDuplicates(params *metrics.TimeSeriesParams) {
	params.Metrics = []string{
		"server.cpu_usage_percent",
		"server.memory_usage_mb",
		"server.cpu_usage_percent",
	}
	serverID := uuid.MustParse(queryRangeCoreServerAID)
	groupID := uuid.MustParse(queryRangeCoreGroupID)
	persistentID := uuid.MustParse(queryRangeCorePersistentID)
	params.ServerIDs = []uuid.UUID{serverID, serverID}
	params.ServerGroupIDs = []uuid.UUID{groupID, groupID}
	params.PersistentServerIDs = []uuid.UUID{persistentID, persistentID}
	params.ServerTypes = []string{"SERVER", "PROXY", "SERVER"}
}

func parseQueryRangeCoreQuery(t *testing.T, rawQuery string) url.Values {
	t.Helper()
	query, err := url.ParseQuery(rawQuery)
	require.NoError(t, err, "test query should parse")
	return query
}
