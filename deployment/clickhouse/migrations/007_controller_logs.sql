CREATE TABLE IF NOT EXISTS controller_logs (
    controller_id LowCardinality(String),
    network_id Nullable(UUID),
    network_name LowCardinality(String) DEFAULT '',
    timestamp DateTime64(3),
    level LowCardinality(String),
    message String CODEC(ZSTD(1)),
    caller String CODEC(ZSTD(1)),
    fields String CODEC(ZSTD(1)),
    expires_at DateTime64(3) DEFAULT now() + INTERVAL 1 DAY,

    INDEX idx_level level TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_network_id network_id TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_message message TYPE tokenbf_v1(32768, 3, 0) GRANULARITY 4
)
ENGINE = MergeTree
PARTITION BY toDate(timestamp)
ORDER BY (controller_id, timestamp)
TTL toDateTime(expires_at);
