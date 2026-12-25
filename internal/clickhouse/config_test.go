package clickhouse

import (
	"strings"
	"testing"
	"time"
)

func loadConfigFrom(values map[string]string) Config {
	return loadConfig(func(key string) string {
		return values[key]
	})
}

func TestLoadConfigDefaults(t *testing.T) {
	if got, want := loadConfigFrom(nil), DefaultConfig(); got != want {
		t.Errorf("loadConfig() = %+v, want %+v", got, want)
	}
}

func TestLoadConfigEnvironmentMappings(t *testing.T) {
	values := map[string]string{
		"CLICKHOUSE_MAX_OPEN_CONNS":                     "20",
		"CLICKHOUSE_MAX_IDLE_CONNS":                     "10",
		"CLICKHOUSE_CONN_MAX_LIFETIME":                  "30m",
		"CLICKHOUSE_DIAL_TIMEOUT":                       "30s",
		"CLICKHOUSE_COMPRESSION":                        " ZsTd ",
		"CLICKHOUSE_COMPRESSION_LEVEL":                  "7",
		"CLICKHOUSE_MAX_MEMORY_USAGE":                   "1000000000",
		"CLICKHOUSE_MAX_BYTES_BEFORE_EXTERNAL_GROUP_BY": "500000000",
		"CLICKHOUSE_MAX_BYTES_BEFORE_EXTERNAL_SORT":     "400000000",
		"CLICKHOUSE_MAX_THREADS":                        "4",
		"CLICKHOUSE_READ_OVERFLOW_MODE":                 "throw",
		"CLICKHOUSE_OPTIMIZE_AGGREGATION_IN_ORDER":      "0",
	}
	want := Config{
		MaxOpenConns:                20,
		MaxIdleConns:                10,
		ConnMaxLifetime:             30 * time.Minute,
		DialTimeout:                 30 * time.Second,
		Compression:                 "zstd",
		CompressionLevel:            7,
		MaxMemoryUsage:              1000000000,
		MaxBytesBeforeExternalGroup: 500000000,
		MaxBytesBeforeExternalSort:  400000000,
		MaxThreads:                  4,
		ReadOverflowMode:            "throw",
		OptimizeAggregationInOrder:  false,
	}
	if got := loadConfigFrom(values); got != want {
		t.Errorf("loadConfig() = %+v, want %+v", got, want)
	}
}

func TestPositiveInt(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  int
	}{
		{name: "empty", value: "", want: 7},
		{name: "invalid", value: "invalid", want: 7},
		{name: "zero", value: "0", want: 7},
		{name: "negative", value: "-1", want: 7},
		{name: "minimum", value: "1", want: 1},
		{name: "positive", value: "42", want: 42},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := positiveInt(tt.value, 7); got != tt.want {
				t.Errorf("positiveInt(%q, 7) = %d, want %d", tt.value, got, tt.want)
			}
		})
	}
}

func TestNonNegativeInt(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  int
	}{
		{name: "empty", value: "", want: 7},
		{name: "invalid", value: "invalid", want: 7},
		{name: "negative", value: "-1", want: 7},
		{name: "zero", value: "0", want: 0},
		{name: "positive", value: "42", want: 42},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := nonNegativeInt(tt.value, 7); got != tt.want {
				t.Errorf("nonNegativeInt(%q, 7) = %d, want %d", tt.value, got, tt.want)
			}
		})
	}
}

func TestPositiveInt64(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  int64
	}{
		{name: "empty", value: "", want: 7},
		{name: "invalid", value: "invalid", want: 7},
		{name: "zero", value: "0", want: 7},
		{name: "negative", value: "-1", want: 7},
		{name: "minimum", value: "1", want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := positiveInt64(tt.value, 7); got != tt.want {
				t.Errorf("positiveInt64(%q, 7) = %d, want %d", tt.value, got, tt.want)
			}
		})
	}
}

func TestPositiveDuration(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{name: "empty", value: "", want: time.Second},
		{name: "invalid", value: "invalid", want: time.Second},
		{name: "zero", value: "0s", want: time.Second},
		{name: "negative", value: "-1ns", want: time.Second},
		{name: "minimum", value: "1ns", want: time.Nanosecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := positiveDuration(tt.value, time.Second); got != tt.want {
				t.Errorf("positiveDuration(%q, 1s) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestConfiguredStrings(t *testing.T) {
	tests := []struct {
		name       string
		value      string
		normalized bool
		want       string
	}{
		{name: "compression empty", value: "", normalized: true, want: "fallback"},
		{name: "compression whitespace", value: "  ", normalized: true, want: ""},
		{name: "compression normalized", value: " ZsTd ", normalized: true, want: "zstd"},
		{name: "overflow empty", value: "", want: "fallback"},
		{name: "overflow unchanged", value: " THROW ", want: " THROW "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := configuredString(tt.value, "fallback")
			if tt.normalized {
				got = normalizedString(tt.value, "fallback")
			}
			if got != tt.want {
				t.Errorf("configured string for %q = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

func TestConfiguredBool(t *testing.T) {
	tests := []struct {
		name     string
		value    string
		fallback bool
		want     bool
	}{
		{name: "empty uses true fallback", value: "", fallback: true, want: true},
		{name: "empty uses false fallback", value: "", fallback: false, want: false},
		{name: "true", value: "true", want: true},
		{name: "one", value: "1", want: true},
		{name: "false", value: "false", fallback: true, want: false},
		{name: "zero", value: "0", fallback: true, want: false},
		{name: "uppercase", value: "TRUE", fallback: true, want: false},
		{name: "whitespace", value: " true ", fallback: true, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := configuredBool(tt.value, tt.fallback); got != tt.want {
				t.Errorf("configuredBool(%q, %t) = %t, want %t", tt.value, tt.fallback, got, tt.want)
			}
		})
	}
}

func TestConfig_QuerySettings(t *testing.T) {
	cfg := DefaultConfig()
	settings := cfg.QuerySettings()

	// Verify SETTINGS clause format
	if !strings.Contains(settings, "SETTINGS") {
		t.Error("QuerySettings should start with SETTINGS keyword")
	}
	if !strings.Contains(settings, "max_memory_usage = 500000000") {
		t.Errorf("QuerySettings should contain max_memory_usage, got: %s", settings)
	}
	if !strings.Contains(settings, "max_bytes_before_external_group_by = 250000000") {
		t.Errorf("QuerySettings should contain max_bytes_before_external_group_by, got: %s", settings)
	}
	if !strings.Contains(settings, "max_bytes_before_external_sort = 250000000") {
		t.Errorf("QuerySettings should contain max_bytes_before_external_sort, got: %s", settings)
	}
	if !strings.Contains(settings, "max_threads = 2") {
		t.Errorf("QuerySettings should contain max_threads, got: %s", settings)
	}
	if !strings.Contains(settings, "read_overflow_mode = 'break'") {
		t.Errorf("QuerySettings should contain read_overflow_mode, got: %s", settings)
	}
	if !strings.Contains(settings, "optimize_aggregation_in_order = 1") {
		t.Errorf("QuerySettings should contain optimize_aggregation_in_order, got: %s", settings)
	}
}
