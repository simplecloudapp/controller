package web

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type queryRangeCoreValidationTest struct {
	name      string
	networkID string
	rawQuery  string
	wantError string
}

var queryRangeCoreValidationTests = []queryRangeCoreValidationTest{
	{
		name:      "network ID format",
		networkID: "not-a-network-uuid",
		rawQuery:  "",
		wantError: "Invalid network ID format",
	},
	{
		name:      "metrics absent",
		rawQuery:  "from=" + queryRangeCoreFrom + "&to=" + queryRangeCoreTo,
		wantError: "metrics parameter is required",
	},
	{
		name:      "metrics blank CSV",
		rawQuery:  "metrics=%20,%20&from=" + queryRangeCoreFrom + "&to=" + queryRangeCoreTo,
		wantError: "metrics parameter is required",
	},
	{
		name:      "from absent",
		rawQuery:  "metrics=server.player_count&to=" + queryRangeCoreTo,
		wantError: "from parameter is required",
	},
	{
		name:      "from invalid",
		rawQuery:  "metrics=server.player_count&from=not-a-time&to=" + queryRangeCoreTo,
		wantError: "Invalid from timestamp format (use RFC3339)",
	},
	{
		name:      "to absent",
		rawQuery:  "metrics=server.player_count&from=" + queryRangeCoreFrom,
		wantError: "to parameter is required",
	},
	{
		name:      "to invalid",
		rawQuery:  "metrics=server.player_count&from=" + queryRangeCoreFrom + "&to=not-a-time",
		wantError: "Invalid to timestamp format (use RFC3339)",
	},
	{
		name: "range exceeds maximum",
		rawQuery: "metrics=server.player_count&from=" + queryRangeCoreFrom +
			"&to=2032-06-14T08:00:01Z",
		wantError: "Time range exceeds maximum of 168h0m0s",
	},
	{
		name:      "step invalid",
		rawQuery:  queryRangeCoreBaseQuery() + "&step=five-minutes",
		wantError: "Invalid step format (e.g., 5m, 1h)",
	},
	{
		name:      "group by invalid",
		rawQuery:  queryRangeCoreBaseQuery() + "&group_by=unknown",
		wantError: "invalid group_by parameter",
	},
	{
		name:      "aggregation invalid",
		rawQuery:  queryRangeCoreBaseQuery() + "&aggregation=median",
		wantError: "invalid aggregation parameter",
	},
	{
		name:      "server IDs invalid",
		rawQuery:  queryRangeCoreBaseQuery() + "&server_ids=not-a-uuid",
		wantError: "Invalid server_ids format",
	},
	{
		name:      "server group IDs invalid",
		rawQuery:  queryRangeCoreBaseQuery() + "&server_group_ids=not-a-uuid",
		wantError: "Invalid server_group_ids format",
	},
	{
		name:      "persistent server IDs invalid",
		rawQuery:  queryRangeCoreBaseQuery() + "&persistent_server_ids=not-a-uuid",
		wantError: "Invalid persistent_server_ids format",
	},
}

func TestBuildMetricsQueryRangeDecisionValidation(t *testing.T) {
	for _, test := range queryRangeCoreValidationTests {
		t.Run(test.name, func(t *testing.T) {
			networkID := test.networkID
			if networkID == "" {
				networkID = queryRangeCoreNetworkID
			}

			decision, validationErr := buildMetricsQueryRangeDecision(
				networkID,
				parseQueryRangeCoreQuery(t, test.rawQuery),
			)

			require.NotNil(t, validationErr, "invalid query should return the typed validation error")
			assert.IsType(
				t,
				&metricsQueryRangeValidationError{},
				validationErr,
				"validation failure should use the query-range error type",
			)
			assert.Equal(t, test.wantError, validationErr.Error(), "validation message should match the HTTP contract")
			assert.Equal(t, metricsQueryRangeDecision{}, decision, "invalid query should not return a partial decision")
		})
	}
}
