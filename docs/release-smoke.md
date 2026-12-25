# Controller release smoke procedure

Run `make smoke` before a release. The command is intentionally separate from
`make test-fast` and `make check`; its realistic warm-cache budget is under one
minute, with additional time required for the first PostgreSQL and NATS image
pull.

## Prerequisites

- A working Docker daemon.
- `dbmate` on `PATH`.
- Enough local capacity to run PostgreSQL 17, NATS 2, and race-enabled Go
  processes.

Missing infrastructure is a hard failure, not a skipped test.

## What it proves

The procedure builds the real production controller composition with the race
detector and runs isolated, named scenarios against a migrated PostgreSQL clone
and real NATS:

1. Startup reaches `/readyz` with PostgreSQL and NATS healthy, `/livez` passes,
   and SIGTERM produces a clean exit.
2. The HTTP API authenticates a network, registers a serverhost, and creates an
   active server group. Reconciliation sends the exact protobuf start request
   to the proto-driven fake serverhost. Starting and status messages travel
   back through real NATS and update controller state. An HTTP desired-state
   change sends one exact empty-payload stop request. The ephemeral server then
   enters `CLEANUP`; when the serverhost publishes cleanup-complete, production
   behavior deletes its database row rather than persisting it as `STOPPED`.
3. Two independently identified production processes contend for one database
   lease. Only the persisted leader performs the first leader-only assignment.
   After that process stops and the test explicitly expires its lease, the
   follower takes leadership and performs the next assignment exactly once.
   The test observes two later successful follower leader ticks before checking
   the final exact action counts, so a duplicate post-failover assignment cannot
   pass merely because the first assignment was observed.

The only direct database seed in the control scenario is a bootstrap network
credential. Network registration requires authentication, so there is no
unauthenticated API route capable of creating that first credential.

The leadership scenario separately seeds two minimal leader-work fixtures. Each
fixture is one unassigned `mc_networks` row plus one active `serverhosts` row
whose recent keepalive makes the network eligible for assignment. This direct
seed is test bootstrap, not exercised behavior: the control scenario already
covers network and serverhost registration through the production HTTP API,
while the leadership scenario isolates election and scheduling. It never seeds
`assigned_controller_id`; the production leader tick must discover and assign
each network.

The smoke cadence is accelerated through normal controller configuration:
production remains at a five-second reconciliation tick, leader work every two
ticks, and a thirty-second lease. Targeted serverhost version sync is disabled
for the smoke because it calls the external SimpleCloud registry; that service
is outside the PostgreSQL/NATS release harness.

## What it does not prove

This is not the exhaustive integration suite, a cross-component compatibility
test, a registry/Valkey/ClickHouse test, a Minecraft process test, or a UI test.
The fake serverhost models only the generated protobuf and NATS boundary.
