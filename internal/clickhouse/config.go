package clickhouse

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all ClickHouse configuration settings
type Config struct {
	// Connection pool settings
	MaxOpenConns     int
	MaxIdleConns     int
	ConnMaxLifetime  time.Duration
	DialTimeout      time.Duration
	Compression      string
	CompressionLevel int

	// Query settings
	MaxMemoryUsage              int64
	MaxBytesBeforeExternalGroup int64
	MaxBytesBeforeExternalSort  int64
	MaxThreads                  int
	ReadOverflowMode            string
	OptimizeAggregationInOrder  bool
}

// DefaultConfig returns the default configuration matching current hardcoded values
func DefaultConfig() Config {
	return Config{
		// Connection pool defaults
		MaxOpenConns:     10,
		MaxIdleConns:     5,
		ConnMaxLifetime:  10 * time.Minute,
		DialTimeout:      10 * time.Second,
		Compression:      "lz4",
		CompressionLevel: 3,

		// Query settings defaults (for 3.36GB server)
		MaxMemoryUsage:              500000000, // 500MB
		MaxBytesBeforeExternalGroup: 250000000, // 250MB - spill GROUP BY to disk
		MaxBytesBeforeExternalSort:  250000000, // 250MB - spill ORDER BY to disk
		MaxThreads:                  2,
		ReadOverflowMode:            "break",
		OptimizeAggregationInOrder:  true, // More memory-efficient aggregation
	}
}

// LoadConfig loads configuration from environment variables with defaults
func LoadConfig() Config {
	return loadConfig(os.Getenv)
}

func loadConfig(getenv func(string) string) Config {
	cfg := DefaultConfig()

	// Connection pool settings
	cfg.MaxOpenConns = positiveInt(getenv("CLICKHOUSE_MAX_OPEN_CONNS"), cfg.MaxOpenConns)
	cfg.MaxIdleConns = positiveInt(getenv("CLICKHOUSE_MAX_IDLE_CONNS"), cfg.MaxIdleConns)
	cfg.ConnMaxLifetime = positiveDuration(getenv("CLICKHOUSE_CONN_MAX_LIFETIME"), cfg.ConnMaxLifetime)
	cfg.DialTimeout = positiveDuration(getenv("CLICKHOUSE_DIAL_TIMEOUT"), cfg.DialTimeout)
	cfg.Compression = normalizedString(getenv("CLICKHOUSE_COMPRESSION"), cfg.Compression)
	cfg.CompressionLevel = nonNegativeInt(getenv("CLICKHOUSE_COMPRESSION_LEVEL"), cfg.CompressionLevel)

	// Query settings
	cfg.MaxMemoryUsage = positiveInt64(getenv("CLICKHOUSE_MAX_MEMORY_USAGE"), cfg.MaxMemoryUsage)
	cfg.MaxBytesBeforeExternalGroup = positiveInt64(
		getenv("CLICKHOUSE_MAX_BYTES_BEFORE_EXTERNAL_GROUP_BY"),
		cfg.MaxBytesBeforeExternalGroup,
	)
	cfg.MaxBytesBeforeExternalSort = positiveInt64(
		getenv("CLICKHOUSE_MAX_BYTES_BEFORE_EXTERNAL_SORT"),
		cfg.MaxBytesBeforeExternalSort,
	)
	cfg.MaxThreads = positiveInt(getenv("CLICKHOUSE_MAX_THREADS"), cfg.MaxThreads)
	cfg.ReadOverflowMode = configuredString(getenv("CLICKHOUSE_READ_OVERFLOW_MODE"), cfg.ReadOverflowMode)
	cfg.OptimizeAggregationInOrder = configuredBool(
		getenv("CLICKHOUSE_OPTIMIZE_AGGREGATION_IN_ORDER"),
		cfg.OptimizeAggregationInOrder,
	)

	return cfg
}

func positiveInt(value string, fallback int) int {
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func nonNegativeInt(value string, fallback int) int {
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 0 {
		return fallback
	}
	return parsed
}

func positiveInt64(value string, fallback int64) int64 {
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func positiveDuration(value string, fallback time.Duration) time.Duration {
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func normalizedString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return strings.ToLower(strings.TrimSpace(value))
}

func configuredString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func configuredBool(value string, fallback bool) bool {
	if value == "" {
		return fallback
	}
	return value == "true" || value == "1"
}

// QuerySettings returns the SETTINGS clause for ClickHouse queries
func (c Config) QuerySettings() string {
	optimizeAgg := 0
	if c.OptimizeAggregationInOrder {
		optimizeAgg = 1
	}
	return fmt.Sprintf(`SETTINGS
	max_memory_usage = %d,
	max_bytes_before_external_group_by = %d,
	max_bytes_before_external_sort = %d,
	max_threads = %d,
	read_overflow_mode = '%s',
	optimize_aggregation_in_order = %d`,
		c.MaxMemoryUsage,
		c.MaxBytesBeforeExternalGroup,
		c.MaxBytesBeforeExternalSort,
		c.MaxThreads,
		c.ReadOverflowMode,
		optimizeAgg)
}
