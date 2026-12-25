-- Optimize retention: reduce raw table TTL since hourly materialized views cover >12h queries.

-- Raw tables: reduce from 7 days to 2 days (only queried directly for <12h ranges)
ALTER TABLE otel_metrics_histogram MODIFY TTL TimeUnix + INTERVAL 2 DAY;
ALTER TABLE otel_metrics_gauge MODIFY TTL TimeUnix + INTERVAL 2 DAY;
