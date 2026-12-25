//go:build integration

package web

import (
	"encoding/json"
	"fmt"
	"net/http"

	"controller-v2/internal/metrics"
)

func metricsQueryRangeContractExpectation(
	scenario metricsQueryRangeScenario,
) httpContractExpectation {
	if status, message, ok := metricsQueryRangeErrorContract(scenario.name); ok {
		return errorJSONContract(status, message)
	}

	result := scenario.backendResult
	if result == nil {
		result = metricsRangeSingleResult()
	}
	cacheHeader := "MISS"
	if scenario.cacheHit != nil {
		result = scenario.cacheHit
		cacheHeader = "HIT"
	}
	expectation := cachedJSONContract(cacheHeader, nil)
	expectation.body = metricsResultContractObject(result)
	return expectation
}

func metricsResultContractObject(result *metrics.TimeSeriesResult) map[string]any {
	encoded, err := json.Marshal(result)
	if err != nil {
		panic(fmt.Sprintf("encode deliberate metrics response: %v", err))
	}
	var body map[string]any
	if err := json.Unmarshal(encoded, &body); err != nil {
		panic(fmt.Sprintf("decode deliberate metrics response: %v", err))
	}
	return body
}

var metricsQueryRangeErrorContracts = map[string]namedErrorContract{
	"metrics_required_absent":        {http.StatusBadRequest, "metrics parameter is required"},
	"metrics_required_blank":         {http.StatusBadRequest, "metrics parameter is required"},
	"from_required":                  {http.StatusBadRequest, "from parameter is required"},
	"to_required":                    {http.StatusBadRequest, "to parameter is required"},
	"from_timestamp_invalid":         {http.StatusBadRequest, "Invalid from timestamp format (use RFC3339)"},
	"to_timestamp_invalid":           {http.StatusBadRequest, "Invalid to timestamp format (use RFC3339)"},
	"step_format_invalid":            {http.StatusBadRequest, "Invalid step format (e.g., 5m, 1h)"},
	"range_exceeds_maximum":          {http.StatusBadRequest, "Time range exceeds maximum of 168h0m0s"},
	"group_by_invalid":               {http.StatusBadRequest, "invalid group_by parameter"},
	"aggregation_invalid":            {http.StatusBadRequest, "invalid aggregation parameter"},
	"server_ids_invalid":             {http.StatusBadRequest, "Invalid server_ids format"},
	"server_group_ids_invalid":       {http.StatusBadRequest, "Invalid server_group_ids format"},
	"persistent_server_ids_invalid":  {http.StatusBadRequest, "Invalid persistent_server_ids format"},
	"range_reversed_reaches_backend": {http.StatusInternalServerError, "Failed to query metrics"},
	"range_equal_reaches_backend":    {http.StatusInternalServerError, "Failed to query metrics"},
	"backend_error":                  {http.StatusInternalServerError, "Failed to query metrics"},
	"backend_unavailable":            {http.StatusServiceUnavailable, "Metrics service not available"},
	"network_header_required":        {http.StatusBadRequest, "X-Network-ID header is required"},
	"credential_required":            {http.StatusUnauthorized, "Authorization header or X-Network-Credential header is required"},
	"malformed_bearer_authorization": {http.StatusUnauthorized, "JWT authentication not configured"},
	"wrong_password":                 {http.StatusUnauthorized, "invalid credentials"},
	"cross_network_password":         {http.StatusUnauthorized, "invalid credentials"},
	"nonexistent_network":            {http.StatusUnauthorized, "invalid credentials"},
	"malformed_network_id":           {http.StatusUnauthorized, "invalid credentials: invalid network ID"},
}

func metricsQueryRangeErrorContract(name string) (int, string, bool) {
	contract, ok := metricsQueryRangeErrorContracts[name]
	return contract.status, contract.message, ok
}
