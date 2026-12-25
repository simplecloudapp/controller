#!/usr/bin/env bash
# Check for the network state history id, run by CI: it must be another one on
# every server process that becomes primary, so that a client never takes the
# revisions of a new primary for those of the old one.
#
# It starts a Postgres 18 primary and a streaming standby from the image that
# production runs under CloudNativePG, and installs the history id function
# from the migration. It checks that the read fails on the standby. It kills
# the primary (a failover) and promotes the standby the way CloudNativePG
# does: `pg_ctl -w promote`. While that runs, a client loop keeps trying one
# REPEATABLE READ transaction that reads the history id, as the relay does,
# and writes it to a row. Every attempt before the promotion fails as
# read-only. Then it starts two servers from one base backup of the old
# primary, as two restores of one backup would, and restarts one of them.
# The script fails unless every transaction that committed on the promoted
# standby read another history id than the old primary's, the two restored
# servers read different ones, and the restart changed one.
#
# Needs Docker. Removes its containers and network on exit.
set -euo pipefail

image=${POSTGRES_IMAGE:-ghcr.io/cloudnative-pg/postgresql:18}
repo=$(cd "$(dirname "$0")/.." && pwd)
migration="${repo}/db/migrations/20261117120000_add_network_state_revisions.sql"
prefix="sc-history-check-$$"
network="${prefix}"
primary="${prefix}-primary"
standby="${prefix}-standby"
restored_a="${prefix}-restored-a"
restored_b="${prefix}-restored-b"
watcher_log="$(mktemp)"
base_backup="$(mktemp)"

cleanup() {
	docker rm --force "${primary}" "${standby}" "${restored_a}" "${restored_b}" >/dev/null 2>&1 || true
	docker network rm "${network}" >/dev/null 2>&1 || true
	rm -f "${watcher_log}" "${base_backup}"
}
trap cleanup EXIT

psql_in() {
	local container=$1
	shift
	docker exec --interactive "${container}" psql --no-psqlrc --quiet --tuples-only --no-align \
		--host 127.0.0.1 --username postgres --dbname postgres --set ON_ERROR_STOP=1 "$@"
}

wait_ready() {
	local container=$1
	for _ in $(seq 1 100); do
		if docker exec "${container}" pg_isready --host 127.0.0.1 --quiet; then
			return 0
		fi
		sleep 0.2
	done
	docker logs "${container}" >&2
	echo "${container} did not become ready" >&2
	return 1
}

read_history_id() {
	psql_in "$1" --command "SELECT network_state_history_id()"
}

# The install table and the history id function, as the migration has them.
install_sql=$(awk '
	/^CREATE TABLE network_state_install/ { copying = 1 }
	copying { print }
	copying && /^\$\$;$/ { exit }
' "${migration}")
[[ "${install_sql}" == *"CREATE FUNCTION network_state_history_id()"* ]] || {
	echo "the history id function was not found in ${migration}" >&2
	exit 1
}

# Starts a server in a container that outlives it, so the server can restart.
start_restored_server() {
	local container=$1
	docker run --detach --name "${container}" --network "${network}" --entrypoint sleep "${image}" infinity >/dev/null
	docker exec --interactive "${container}" bash -c \
		'mkdir -p /tmp/pgdata && chmod 700 /tmp/pgdata && tar --extract --directory /tmp/pgdata' <"${base_backup}"
	docker exec "${container}" pg_ctl --pgdata /tmp/pgdata --log /tmp/postgres.log --wait start >/dev/null
	wait_ready "${container}"
}

docker network create "${network}" >/dev/null

docker run --detach --name "${primary}" --network "${network}" "${image}" bash -c '
	set -e
	initdb --pgdata /tmp/pgdata --username postgres --auth trust >/dev/null
	echo "host all all 0.0.0.0/0 trust" >> /tmp/pgdata/pg_hba.conf
	echo "host replication all 0.0.0.0/0 trust" >> /tmp/pgdata/pg_hba.conf
	echo "listen_addresses = '"'*'"'" >> /tmp/pgdata/postgresql.conf
	exec postgres -D /tmp/pgdata -c wal_level=replica
' >/dev/null
wait_ready "${primary}"

psql_in "${primary}" <<<"${install_sql}"
psql_in "${primary}" --command "CREATE TABLE probe (
	attempt_at timestamptz NOT NULL DEFAULT clock_timestamp(),
	history_id bigint NOT NULL
)"
old_history_id=$(read_history_id "${primary}")
echo "primary history id before the failover: ${old_history_id}"

# One base backup, with the WAL it needs, for the two restored servers below.
docker exec "${primary}" pg_basebackup --host 127.0.0.1 --username postgres \
	--pgdata - --format tar --wal-method fetch >"${base_backup}"

docker run --detach --name "${standby}" --network "${network}" "${image}" bash -c "
	set -e
	pg_basebackup --host ${primary} --username postgres --pgdata /tmp/pgdata \
		--write-recovery-conf --wal-method stream
	exec postgres -D /tmp/pgdata
" >/dev/null
wait_ready "${standby}"

for _ in $(seq 1 100); do
	streaming=$(psql_in "${primary}" --command "SELECT count(*) FROM pg_stat_replication WHERE state = 'streaming'")
	[[ "${streaming}" == "1" ]] && break
	sleep 0.2
done
[[ "${streaming}" == "1" ]] || { echo "standby is not streaming" >&2; exit 1; }

if standby_read=$(read_history_id "${standby}" 2>&1); then
	echo "FAIL: the history id read succeeded on a standby in recovery: ${standby_read}" >&2
	exit 1
fi
[[ "${standby_read}" == *"network state history id read on a standby"* ]] || {
	echo "FAIL: the read on the standby failed for another reason: ${standby_read}" >&2
	exit 1
}
echo "standby: the history id read fails during recovery, as expected"

# Commits on the primary after this point may be lost, as in a real failover.
docker kill "${primary}" >/dev/null

# The loop runs inside the standby container so each attempt costs only a
# local connection. It stops after 20 committed transactions.
docker exec "${standby}" bash -c "
	committed=0
	failed=0
	while [ \$committed -lt 20 ]; do
		if psql --no-psqlrc --quiet --host 127.0.0.1 --username postgres --dbname postgres \
			--set ON_ERROR_STOP=1 >/dev/null 2>&1 <<'SQL'
BEGIN ISOLATION LEVEL REPEATABLE READ;
INSERT INTO probe (history_id) SELECT network_state_history_id();
COMMIT;
SQL
		then
			committed=\$((committed + 1))
		else
			failed=\$((failed + 1))
			[ \$failed -lt 10 ] || touch /tmp/watcher-failed-ten-times
		fi
	done
	echo \"failed attempts before the first commit: \$failed\"
" >"${watcher_log}" 2>&1 &
watcher=$!

# Let the loop fail on the read-only standby first.
until docker exec "${standby}" test -f /tmp/watcher-failed-ten-times; do
	sleep 0.05
done

# CloudNativePG's PromoteAndWait: pg_ctl -D <pgdata> -w promote -t <timeout>.
docker exec "${standby}" pg_ctl --pgdata /tmp/pgdata --wait --timeout 60 promote >/dev/null
wait "${watcher}"
cat "${watcher_log}"

promoted_history_id=$(read_history_id "${standby}")
echo "promoted standby history id: ${promoted_history_id}"
echo "rows committed on the promoted standby, by history id:"
psql_in "${standby}" --command "SELECT history_id FROM probe ORDER BY attempt_at" | uniq -c

old_id_rows=$(psql_in "${standby}" --command "SELECT count(*) FROM probe WHERE history_id = ${old_history_id}")
other_id_rows=$(psql_in "${standby}" --command "SELECT count(*) FROM probe WHERE history_id <> ${promoted_history_id}")
if [[ "${promoted_history_id}" == "${old_history_id}" || "${old_id_rows}" != "0" || "${other_id_rows}" != "0" ]]; then
	echo "FAIL: ${old_id_rows} committed transactions read the old primary's history id ${old_history_id}," \
		"${other_id_rows} read another one than the promoted standby's ${promoted_history_id}" >&2
	exit 1
fi
echo "PASS: every committed transaction on the promoted standby read history id ${promoted_history_id}," \
	"not the old primary's ${old_history_id}"

start_restored_server "${restored_a}"
start_restored_server "${restored_b}"
restored_a_history_id=$(read_history_id "${restored_a}")
restored_b_history_id=$(read_history_id "${restored_b}")
echo "servers restored from one base backup: ${restored_a_history_id} and ${restored_b_history_id}"
if [[ "${restored_a_history_id}" == "${restored_b_history_id}" ||
	"${restored_a_history_id}" == "${old_history_id}" || "${restored_b_history_id}" == "${old_history_id}" ]]; then
	echo "FAIL: two servers restored from one base backup, or one of them and the old primary, share a history id" >&2
	exit 1
fi
echo "PASS: the two restored servers and the old primary have three different history ids"

docker exec "${restored_a}" pg_ctl --pgdata /tmp/pgdata --log /tmp/postgres.log --wait restart >/dev/null
wait_ready "${restored_a}"
restarted_history_id=$(read_history_id "${restored_a}")
echo "restored server after a restart: ${restarted_history_id}"
if [[ "${restarted_history_id}" == "${restored_a_history_id}" ]]; then
	echo "FAIL: a restart kept the history id ${restarted_history_id}" >&2
	exit 1
fi
echo "PASS: a restart changed the history id"
