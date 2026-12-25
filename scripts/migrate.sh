#!/bin/sh
# Entrypoint of the platform-controller-migrations image. Applies the
# PostgreSQL migrations, then the ClickHouse migrations when CLICKHOUSE_URL is
# set. Safe to run on every start: applied migrations are skipped.
#
# DATABASE_URL             required; PostgreSQL URL, the controller's own value
# CLICKHOUSE_URL           optional; ClickHouse HTTP URL with credentials, e.g.
#                          http://default:secret@clickhouse:8123/?database=default
# MIGRATIONS_WAIT_TIMEOUT  seconds to wait for the databases and the OTel
#                          collector's tables (default 120)
set -eu

timeout=${MIGRATIONS_WAIT_TIMEOUT:-120}

: "${DATABASE_URL:?DATABASE_URL is required}"
dbmate --wait --wait-timeout "${timeout}s" --no-dump-schema \
  --migrations-dir /migrations/postgres up

if [ -z "${CLICKHOUSE_URL:-}" ]; then
  echo "CLICKHOUSE_URL is not set; skipping ClickHouse migrations"
  exit 0
fi

# ClickHouse's HTTP interface runs one statement per request, read from stdin.
ch() {
  if ! out=$(curl --silent --show-error --fail-with-body --data-binary @- "$CLICKHOUSE_URL" 2>&1); then
    echo "ClickHouse query failed: $out" >&2
    return 1
  fi
  [ -z "$out" ] || printf '%s\n' "$out"
}

# Waits until the query on stdin prints a non-zero first line.
wait_for() {
  query=$(cat)
  deadline=$(($(date +%s) + timeout))
  until [ "$(echo "$query" | ch 2>/dev/null | head -n 1)" -gt 0 ] 2>/dev/null; do
    if [ "$(date +%s)" -ge "$deadline" ]; then
      return 1
    fi
    sleep 2
  done
}

echo 'SELECT 1' | wait_for || {
  echo "ClickHouse did not answer within ${timeout}s" >&2
  echo 'SELECT 1' | ch >/dev/null
  exit 1
}

# The OTel collector creates these tables (create_schema: true); migrations
# that alter or read them wait for the collector instead of failing.
otel_tables="'otel_metrics_gauge', 'otel_metrics_histogram', 'otel_metrics_sum', 'otel_traces'"
otel_ready=false
wait_for_otel_tables() {
  $otel_ready && return
  echo "Waiting for the OTel collector's tables"
  echo "SELECT count() = 4 FROM system.tables
    WHERE database = currentDatabase() AND name IN ($otel_tables)" | wait_for || {
    echo "The OTel collector did not create $otel_tables within ${timeout}s." >&2
    echo "Its clickhouse exporter needs create_schema: true and metrics and traces pipelines." >&2
    exit 1
  }
  otel_ready=true
}

echo 'CREATE TABLE IF NOT EXISTS controller_schema_migrations (
  name String,
  applied_at DateTime DEFAULT now()
) ENGINE = MergeTree ORDER BY name' | ch

applied=$(echo 'SELECT name FROM controller_schema_migrations FORMAT TabSeparated' | ch)
record() {
  echo "INSERT INTO controller_schema_migrations (name) VALUES ('$1')" | ch || exit 1
  applied="$applied
$1"
}

# 008 drops controller_logs, so it must never run after 009 recreated it. A
# database migrated before this runner recorded anything already has the v2
# table (with msg); record 007-009 as applied instead of dropping its data.
v2_columns=$(echo "SELECT count() FROM system.columns WHERE database = currentDatabase()
  AND table = 'controller_logs' AND name = 'msg'" | ch)
if [ "$v2_columns" -gt 0 ] && ! echo "$applied" | grep -qxF 008_drop_controller_logs.sql; then
  echo "controller_logs is already the v2 table; recording 007-009 as applied"
  for name in 007_controller_logs.sql 008_drop_controller_logs.sql 009_controller_logs_v2.sql; do
    echo "$applied" | grep -qxF "$name" || record "$name"
  done
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

for file in /migrations/clickhouse/*.sql; do
  name=$(basename "$file")
  case $name in *[!A-Za-z0-9_.-]*) echo "Invalid migration name: $name" >&2; exit 1 ;; esac
  echo "$applied" | grep -qxF "$name" && continue

  grep -q 'otel_' "$file" && wait_for_otel_tables

  # Split into statements: one ends at a line whose code ends with ";".
  rm -f "$work"/*
  awk -v dir="$work" '
    function flush() { if (code) { n++; f = sprintf("%s/%04d.sql", dir, n); printf "%s", buf > f; close(f) } buf = ""; code = 0 }
    { buf = buf $0 "\n"; line = $0; sub(/--.*/, "", line) }
    line ~ /[^ \t\r]/ { code = 1 }
    line ~ /;[ \t\r]*$/ { flush() }
    END { flush() }
  ' "$file"

  for statement in "$work"/*.sql; do
    [ -e "$statement" ] || continue
    # System log tables are optional: ClickHouse creates them on first flush,
    # and a config can disable them (e.g. trace_log and text_log).
    system_table=$(sed -n 's/^[[:space:]]*ALTER TABLE system\.\([A-Za-z0-9_]*\).*/\1/p' "$statement" | head -n 1)
    if [ -n "$system_table" ]; then
      echo 'SYSTEM FLUSH LOGS' | ch >/dev/null 2>&1 || true
      exists=$(echo "SELECT count() FROM system.tables
        WHERE database = 'system' AND name = '$system_table'" | ch)
      if [ "$exists" -eq 0 ]; then
        echo "$name: skipping ALTER TABLE system.$system_table; the table does not exist"
        continue
      fi
    fi
    ch <"$statement"
  done

  record "$name"
  echo "Applied ClickHouse migration $name"
done

echo "ClickHouse migrations are up to date"
