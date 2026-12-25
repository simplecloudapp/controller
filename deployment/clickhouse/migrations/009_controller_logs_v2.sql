CREATE TABLE IF NOT EXISTS controller_logs (
    timestamp DateTime64(3),
    network_id String DEFAULT '',
    network_name String DEFAULT '',
    msg String,
    operation String DEFAULT '',

    level String,
    outcome String,
    controller_id String,
    request_id String,
    duration_ms UInt32 DEFAULT 0,

    method String DEFAULT '',
    path String DEFAULT '',
    status_code UInt16 DEFAULT 0,

    error_type String DEFAULT '',
    error_message String DEFAULT '',

    is_noop String DEFAULT '',

    network_count UInt32 DEFAULT 0,
    db_fetch_duration_ms UInt32 DEFAULT 0,

    raw String,

    pod String DEFAULT '',
    namespace String DEFAULT ''
)
ENGINE = MergeTree()
PARTITION BY toDate(timestamp)
ORDER BY (network_id, network_name, msg, operation, timestamp)
TTL toDate(timestamp) + INTERVAL 30 DAY
SETTINGS index_granularity = 8192;
