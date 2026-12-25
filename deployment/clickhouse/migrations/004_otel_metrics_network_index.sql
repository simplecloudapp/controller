-- Add materialized columns and indexes for network_id to improve query performance
-- This extracts network_id from the Attributes map for faster filtering

-- otel_metrics_histogram
ALTER TABLE otel_metrics_histogram
    ADD COLUMN IF NOT EXISTS network_id String MATERIALIZED Attributes['network_id'];

ALTER TABLE otel_metrics_histogram
    ADD INDEX IF NOT EXISTS idx_network_id network_id TYPE bloom_filter(0.01) GRANULARITY 1;

-- otel_metrics_gauge
ALTER TABLE otel_metrics_gauge
    ADD COLUMN IF NOT EXISTS network_id String MATERIALIZED Attributes['network_id'];

ALTER TABLE otel_metrics_gauge
    ADD INDEX IF NOT EXISTS idx_network_id network_id TYPE bloom_filter(0.01) GRANULARITY 1;

-- otel_metrics_sum
ALTER TABLE otel_metrics_sum
    ADD COLUMN IF NOT EXISTS network_id String MATERIALIZED Attributes['network_id'];

ALTER TABLE otel_metrics_sum
    ADD INDEX IF NOT EXISTS idx_network_id network_id TYPE bloom_filter(0.01) GRANULARITY 1;

