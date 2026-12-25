# Durable rolling restarts

Rolling-restart intent is stored in PostgreSQL's `rolling_restarts` table, scoped
by network and server group. Starting a restart replaces any previous request
with a new operation ID and a cutoff from the database clock. Reconciliation
uses that cutoff with persisted server creation times, so controller restarts
and cache loss do not discard the operation. There is no time limit.

The controller assigned to the network completes an operation once PostgreSQL
contains no older group servers outside `STOPPED` or `CLEANUP`. Completion checks
the observed operation ID so it cannot delete a newer request. Cancellation
removes the operation immediately; an already planned or dispatched stop may
still finish. Deleting the server group also deletes its restart state.

Rolling restarts require `SLOTS` scaling mode. Starting one for another mode
returns HTTP 400.

Status and cancellation return HTTP 500 on database failures. A missing operation
returns inactive status; cancelling an absent operation remains idempotent.
