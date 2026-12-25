-- Add sequence number for proper ordering of logs with same timestamp
ALTER TABLE server_logs ADD COLUMN IF NOT EXISTS sequence UInt64 DEFAULT 0 AFTER timestamp;

-- Add trace_id for grouping related log lines (stack traces, multi-line output)
ALTER TABLE server_logs ADD COLUMN IF NOT EXISTS trace_id Nullable(String) AFTER sequence;

-- Add index on trace_id for efficient filtering
ALTER TABLE server_logs ADD INDEX IF NOT EXISTS idx_trace_id trace_id TYPE bloom_filter(0.01) GRANULARITY 1;

