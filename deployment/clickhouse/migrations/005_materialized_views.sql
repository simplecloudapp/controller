-- Materialized Views for Hourly Metric Rollups
-- These views pre-aggregate metrics data to improve query performance for longer time ranges.
-- The views use SummingMergeTree engine which automatically combines rows with the same key.

-- CPU Usage Hourly Rollup
-- Aggregates server.cpu_usage_percent histogram data into hourly buckets
CREATE MATERIALIZED VIEW IF NOT EXISTS otel_metrics_cpu_hourly
ENGINE = SummingMergeTree()
PARTITION BY toYYYYMM(hour)
ORDER BY (network_id, hour, group_id, server_name)
TTL hour + INTERVAL 90 DAY
AS SELECT
    toStartOfHour(TimeUnix) AS hour,
    Attributes['network_id'] AS network_id,
    Attributes['group_id'] AS group_id,
    Attributes['group_name'] AS group_name,
    Attributes['server_id'] AS server_id,
    Attributes['server_name'] AS server_name,
    Attributes['server_type'] AS server_type,
    Attributes['persistent_server_id'] AS persistent_server_id,
    Attributes['persistent_server_name'] AS persistent_server_name,
    sum(Sum) AS sum_value,
    sum(Count) AS sum_count,
    count() AS sample_count
FROM otel_metrics_histogram
WHERE MetricName = 'server.cpu_usage_percent'
GROUP BY hour, network_id, group_id, group_name, server_id, server_name,
         server_type, persistent_server_id, persistent_server_name;

-- Memory Usage Hourly Rollup
-- Aggregates server.memory_usage_mb histogram data into hourly buckets
CREATE MATERIALIZED VIEW IF NOT EXISTS otel_metrics_memory_hourly
ENGINE = SummingMergeTree()
PARTITION BY toYYYYMM(hour)
ORDER BY (network_id, hour, group_id, server_name)
TTL hour + INTERVAL 90 DAY
AS SELECT
    toStartOfHour(TimeUnix) AS hour,
    Attributes['network_id'] AS network_id,
    Attributes['group_id'] AS group_id,
    Attributes['group_name'] AS group_name,
    Attributes['server_id'] AS server_id,
    Attributes['server_name'] AS server_name,
    Attributes['server_type'] AS server_type,
    Attributes['persistent_server_id'] AS persistent_server_id,
    Attributes['persistent_server_name'] AS persistent_server_name,
    sum(Sum) AS sum_value,
    sum(Count) AS sum_count,
    count() AS sample_count
FROM otel_metrics_histogram
WHERE MetricName = 'server.memory_usage_mb'
GROUP BY hour, network_id, group_id, group_name, server_id, server_name,
         server_type, persistent_server_id, persistent_server_name;

-- Player Count Hourly Rollup
-- Aggregates server.player_count gauge data into hourly buckets
CREATE MATERIALIZED VIEW IF NOT EXISTS otel_metrics_players_hourly
ENGINE = SummingMergeTree()
PARTITION BY toYYYYMM(hour)
ORDER BY (network_id, hour, group_id, server_name)
TTL hour + INTERVAL 90 DAY
AS SELECT
    toStartOfHour(TimeUnix) AS hour,
    Attributes['network_id'] AS network_id,
    Attributes['group_id'] AS group_id,
    Attributes['group_name'] AS group_name,
    Attributes['server_id'] AS server_id,
    Attributes['server_name'] AS server_name,
    Attributes['server_type'] AS server_type,
    Attributes['persistent_server_id'] AS persistent_server_id,
    Attributes['persistent_server_name'] AS persistent_server_name,
    sum(Value) AS sum_value,
    count() AS sample_count
FROM otel_metrics_gauge
WHERE MetricName = 'server.player_count'
GROUP BY hour, network_id, group_id, group_name, server_id, server_name,
         server_type, persistent_server_id, persistent_server_name;
