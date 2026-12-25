# Audit log

The audit log records who changed what in a network, whether they acted as a user
(dashboard JWT) or an API key (network password), and exposes it to the dashboard
behind a permission. This document describes what it records and promises.

## Scope

- **In:** mutations a user or API key triggers over HTTP, once they are
  accepted: a database change that committed, or a command, stop, or workflow
  request that was valid (see section 1 for what "accepted" promises).
- **Out:** reads, denied attempts (operational logs already cover these), and
  routine NATS traffic from the ServerHost/ServerStartWrapper (status, lifecycle).
  The controller's own automatic actions (`system` actor) are also out.
- **Out:** player writes (properties, kick, connect, `PATCH /v0/players`, session
  settings). Game plugins make them at gameplay frequency, so they would
  dominate the table.
- **Out:** properties of server groups, servers, and persistent servers. Networks
  rewrite them constantly, so neither the properties endpoints nor a
  properties change in a group, server, or persistent server update records
  anything.
- **Out:** the serverhost gateway's heartbeat
  (`POST /v0/serverhost-gateway/resolve`), which only bumps a last-connected
  time, and the `POST` routes that change nothing (`/v0/networks/verify`,
  `/v0/serverhosts/verify`, `/v0/metrics/logs/query`).
- **Out:** a server's lifecycle `state`. Game plugins set it through
  `PATCH /v0/servers` with an API key every round, so a state change records
  nothing, whoever makes it.

## 0. API key identity

An API key actor is the `mc_network_passwords` row that matched the request.

- `networkpassword.Checker.Validate` returns the matched key's `id`.
- `AuthCache` stores the key `id`. Entries written before the audit log (`"1"`)
  count as cache misses. The cache does not store the name, so renames take
  effect immediately.
- `NetworkCredentialAuthResult` and `web.AuthResult` carry `APIKeyID`.

## 1. Data model

One flat, append-only row per action. Display names are copied in at write time, so
history survives when a user, key, or resource is deleted. No foreign keys.

| Field           | Type        | Notes                                           |
|-----------------|-------------|-------------------------------------------------|
| `id`            | uuid        | primary key                                     |
| `network_id`    | uuid        |                                                 |
| `occurred_at`   | timestamptz | set by the shell (clock)                        |
| `actor_type`    | text        | `user` \| `api_key`                             |
| `actor_id`      | text        | JWT `id`, or `mc_network_passwords.id`          |
| `actor_name`    | text, null  | user email, or key name (keys may be unnamed)   |
| `action`        | text        | `server_groups.update`, `servers.stop`          |
| `resource_type` | text        | the action's part before the dot: `servers`     |
| `resource_id`   | text        |                                                 |
| `resource_name` | text, null  | snapshot                                        |
| `changes`       | jsonb, null | allowlisted fields only, size-capped            |
| `request_id`    | text        | for correlation only; callers can set it        |
| `client_ip`     | inet, null  | helps trace a leaked key                        |

What we promise:
- **Database changes** (create/update/delete): the audit row is written in the same
  transaction as the change. Both commit, or neither does.
- **Execute actions** (server commands, stop/start, anything that goes to NATS):
  the row means *the request was accepted*, not that it happened on the
  Minecraft server.

`changes`:
- Each action declares which fields it records (allowlist), e.g.
  `server_groups.update` → `max_memory`, `scaling.min_servers`,
  `scaling.max_servers`, …
  A field recorded as the API shows it is named by its JSON path in the
  resource's API, with a dot for each nested object. A value recorded in
  another shape gets its own name, such as `deactivated` for a serverhost's
  `deactivated_at`.
- Never recorded: secret/env-var values, password hashes, plugin config bodies,
  raw console commands, URLs. Record that they changed, not their values.
- Read "before" values inside the same transaction as the write.
- Capped at 8 KiB. If over the cap, record only the names of the changed fields.

Code shape: `internal/audit` builds the row purely from actor, action, resource,
before, after, and the action's allowlist. The shell supplies `id`, `occurred_at`,
and `client_ip`, and does the insert.

Action names are stored and filtered by, so they are permanent.
`internal/audit/actions.go` lists every one, and three tests guard the log
as the API grows:
- `TestActionNamesAreStable` pins the stored names.
- `TestEveryMutatingRouteDeclaresItsAuditAction` makes each route that is not
  a `GET` name its action or say why it records nothing.
- `TestAuditFieldsCoverTheirAPIModel` makes each field of an audited
  resource's API model have a policy or a reason it is left out.

## 2. Storage

**Postgres, one table, `audit_events`.**

Why not ClickHouse: it's optional (disabled without `CLICKHOUSE_DSN`), and
`BatchWriter` drops the oldest entries when it backs up. Neither is acceptable for
an audit log.

- Index `(network_id, occurred_at DESC, id DESC)` for the dashboard timeline.
- Index `(occurred_at)` for retention.
- Retention: a **leader-gated** daily job deletes rows older than
  `AUDIT_RETENTION_DAYS` (default 90) in batches.
- No partitions, no extra filter indexes until we measure a need. If it ever comes
  to partitioning, the primary key becomes `(occurred_at, id)`.
- Volume: before server `state` was left out, game plugins' API keys made 318
  of 363 `servers.update` rows in production. Measure it with a query when
  needed (`SELECT actor_type, action, count(*) FROM audit_events GROUP BY 1, 2`);
  nothing logs it.

## 3. API

```
GET /v0/audit-events
Headers: X-Network-ID
Query:   from, to, action, resource_type, resource_id, actor_id,
         limit (default 50, max 200), cursor
```

```json
{
  "events": [{
    "id": "...", "occurred_at": "...",
    "actor":    {"type": "user", "id": "...", "name": "alice@example.com"},
    "action":   "server_groups.update",
    "resource": {"type": "server_groups", "id": "...", "name": "lobby"},
    "changes":  {"scaling.max_servers": {"from": 2, "to": 4}},
    "request_id": "..."
  }],
  "next_cursor": "opaque"
}
```

- Newest first. The cursor is opaque base64 of `(occurred_at, id)`, matched by a
  tuple comparison. Invalid cursors and bounds return 400.
- Read-only. There are no write endpoints, ever.

## 4. Recording conventions

- **Cascades:** a parent's delete or conversion event stands for what it
  cascades onto child assignments. Deleting a plugin, a plugin collection, a
  server group, or a persistent server removes the assignments that point at
  it; converting between a group and a persistent server re-points them. Those
  assignments get no event of their own.
- **Resource types:** `resource_type` is the action's part before the dot,
  which names the permission resource the action falls under, so some kinds
  of object are recorded under another's type and told apart by their action:
  - Plugin collections are `plugins`, with the collection's ID as
    `resource_id` (`plugins.create_collection`, `plugins.add_collection_plugin`, …).
  - Collection assignments are `plugin_assignments`, with the collection
    assignment's ID (`plugin_assignments.install_collection`, …).
  - API keys are `networks`, with the network's ID. The key's ID and name are
    in `changes` (`networks.create_api_key`, `networks.delete_api_key`).
  - The network encryption key is `serverhosts` when it is registered and
    `secrets` when it is deleted; Resource IDs below says which ID each uses.
- **Resource IDs:**
  - Environment variables and secrets are identified by their key.
  - `serverhosts.register_encryption_key` is recorded on the serverhost that
    registered the key, or with the network ID as `resource_id` when the
    request names no serverhost.
  - `secrets.delete_encryption_key` is recorded with the network ID as
    `resource_id`, because the key belongs to the network.
- **No-op updates:** an update that leaves every recorded field as it was
  records nothing. That includes an update whose only change is to a field
  outside the action's allowlist.
- **Idempotent actions:** `server_groups.cancel_rolling_restart` and
  `server_groups.clear_start_queue` record every successful request, even when
  there was nothing to cancel or clear.
- **Value bounds:** `actor_name` and `resource_name` are truncated to 256 runes,
  `request_id` to 128 runes, never splitting a character. `changes` has its own
  8 KiB cap.

## 5. Rollout

- Run `dbmate up` against production **before** the controller image with the
  audit log is deployed. The controller does not migrate on startup, and the
  Flux image PR is merged by hand.
- If the image goes out first, every audited request returns 500 until the
  migration has run, because a failed audit insert aborts the request.
- The migration only adds `audit_events` and its indexes, so the old binary runs
  fine on the migrated schema.
- Every audited request inserts into `audit_events`, so a later migration on
  that table must not hold a lock that blocks inserts (build indexes
  `CONCURRENTLY`), or every write to the controller waits on it.

## 6. Access

- New resource `audit_log`, action `read`, checked with the normal
  `requirePermission`. It is network-wide: a reader sees every event, including
  events on resources they couldn't otherwise read.
- Wildcard grants (`*` resource) include it, so admins/owners see it with no
  dashboard change. Other roles get it by an explicit `audit_log:read` grant.
- **API keys are rejected** (403), even though they otherwise have full access.
- The dashboard's auth server should offer `audit_log:read` as a grantable
  permission (cross-repo).
