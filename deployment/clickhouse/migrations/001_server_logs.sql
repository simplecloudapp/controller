CREATE TABLE IF NOT EXISTS server_logs (
    -- Core identifiers (always present)
    network_id UUID,
    network_name LowCardinality(String),
    server_id UUID,
    
    -- Parent reference (mutually exclusive - one will be null)
    server_group_id Nullable(UUID),
    server_group_name LowCardinality(String) DEFAULT '',
    persistent_server_id Nullable(UUID),
    persistent_server_name LowCardinality(String) DEFAULT '',
    
    -- Server metadata
    server_name String CODEC(ZSTD(1)),
    server_type LowCardinality(String),
    numerical_id Int32,
    tags Array(String),
    
    -- Host information
    serverhost_id Nullable(UUID),
    serverhost_name LowCardinality(String) DEFAULT '',
    
    -- Log data
    timestamp DateTime64(3),
    severity LowCardinality(String),
    message String CODEC(ZSTD(1)),
    
    -- TTL management
    expires_at DateTime64(3) DEFAULT now() + INTERVAL 7 DAY,
    
    -- Indexes for query patterns
    INDEX idx_message message TYPE tokenbf_v1(32768, 3, 0) GRANULARITY 4,
    INDEX idx_severity severity TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_server_group_id server_group_id TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_persistent_server_id persistent_server_id TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_tags tags TYPE bloom_filter(0.01) GRANULARITY 1
)
ENGINE = MergeTree
PARTITION BY toDate(timestamp)
ORDER BY (network_id, server_id, timestamp)
TTL toDateTime(expires_at);

