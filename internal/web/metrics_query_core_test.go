package web

import (
	"net/url"
	"testing"

	"controller-v2/internal/metrics"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	metricsQueryCoreNetworkID    = "15000000-0000-0000-0000-000000000021"
	metricsQueryCoreServerID     = "25000000-0000-0000-0000-000000000021"
	metricsQueryCoreGroupID      = "35000000-0000-0000-0000-000000000021"
	metricsQueryCorePersistentID = "45000000-0000-0000-0000-000000000021"
)

func TestBuildMetricsQueryDecisionConstructsBackendParams(t *testing.T) {
	query := url.Values{
		"metric":                {"server.player_count"},
		"group_by":              {"server_group_name"},
		"server_ids":            {metricsQueryCoreServerID},
		"server_group_ids":      {metricsQueryCoreGroupID},
		"persistent_server_ids": {metricsQueryCorePersistentID},
		"server_type":           {"server, proxy"},
	}

	decision, validationErr := buildMetricsQueryDecision(metricsQueryCoreNetworkID, query)

	require.Nil(t, validationErr)
	assert.Equal(t, metrics.InstantParams{
		NetworkID:           uuid.MustParse(metricsQueryCoreNetworkID),
		Metric:              "server.player_count",
		GroupBy:             "server_group_name",
		ServerIDs:           []uuid.UUID{uuid.MustParse(metricsQueryCoreServerID)},
		ServerGroupIDs:      []uuid.UUID{uuid.MustParse(metricsQueryCoreGroupID)},
		PersistentServerIDs: []uuid.UUID{uuid.MustParse(metricsQueryCorePersistentID)},
		ServerTypes:         []string{"SERVER", "PROXY"},
	}, decision.params)
	assert.Equal(
		t,
		buildMetricsCacheKey("instant", metricsQueryCoreNetworkID, sortedQueryString(query)),
		decision.cacheKey,
	)
}

func TestBuildMetricsQueryDecisionPreservesValidationMessages(t *testing.T) {
	tests := []struct {
		name      string
		networkID string
		query     url.Values
		want      string
	}{
		{
			name:      "network ID is validated first",
			networkID: "invalid",
			query:     url.Values{},
			want:      "Invalid network ID format",
		},
		{
			name:      "metric is required",
			networkID: metricsQueryCoreNetworkID,
			query:     url.Values{},
			want:      "metric parameter is required",
		},
		{
			name:      "server IDs",
			networkID: metricsQueryCoreNetworkID,
			query: url.Values{
				"metric":     {"server.player_count"},
				"server_ids": {"invalid"},
			},
			want: "Invalid server_ids format",
		},
		{
			name:      "server group IDs",
			networkID: metricsQueryCoreNetworkID,
			query: url.Values{
				"metric":           {"server.player_count"},
				"server_group_ids": {"invalid"},
			},
			want: "Invalid server_group_ids format",
		},
		{
			name:      "persistent server IDs",
			networkID: metricsQueryCoreNetworkID,
			query: url.Values{
				"metric":                {"server.player_count"},
				"persistent_server_ids": {"invalid"},
			},
			want: "Invalid persistent_server_ids format",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, validationErr := buildMetricsQueryDecision(test.networkID, test.query)

			require.NotNil(t, validationErr)
			assert.Equal(t, test.want, validationErr.Error())
		})
	}
}
