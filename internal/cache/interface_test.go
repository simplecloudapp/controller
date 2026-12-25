package cache

import (
	"encoding/json"
	"testing"
)

func TestServerMetricsCPUUsageJSONContract(t *testing.T) {
	t.Parallel()

	const wantCPUUsage = 42.5
	encoded, err := json.Marshal(ServerMetrics{CPUUsage: wantCPUUsage})
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatalf("json.Unmarshal() fields error = %v", err)
	}
	if _, ok := fields["cpu_usage"]; !ok {
		t.Fatalf("JSON fields = %v, want cpu_usage", fields)
	}
	if _, ok := fields["CPUUsage"]; ok {
		t.Fatalf("JSON fields = %v, do not want CPUUsage", fields)
	}

	var decoded ServerMetrics
	if err := json.Unmarshal([]byte(`{"cpu_usage":42.5}`), &decoded); err != nil {
		t.Fatalf("json.Unmarshal() metrics error = %v", err)
	}
	if decoded.CPUUsage != wantCPUUsage {
		t.Fatalf("CPUUsage = %v, want %v", decoded.CPUUsage, wantCPUUsage)
	}
}
