ALTER TABLE otel_metrics_histogram MODIFY TTL TimeUnix + INTERVAL 7 DAY;
ALTER TABLE otel_metrics_sum MODIFY TTL TimeUnix + INTERVAL 7 DAY;
ALTER TABLE otel_metrics_gauge MODIFY TTL TimeUnix + INTERVAL 7 DAY;
ALTER TABLE otel_traces MODIFY TTL Timestamp + INTERVAL 3 DAY;

ALTER TABLE system.trace_log MODIFY TTL event_time + INTERVAL 1 DAY;
ALTER TABLE system.text_log MODIFY TTL event_time + INTERVAL 1 DAY;
ALTER TABLE system.part_log MODIFY TTL event_time + INTERVAL 3 DAY;
