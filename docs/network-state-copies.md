# Network state copies

Clients (the plugins built on cloud-api) can keep a copy of their network's
servers, server groups and persistent servers. The controller that owns the
network sends each change as a batch, and a pulse every 5 seconds. A copy can
answer reads, so reads do not need the HTTP API. This page is for the person
who switches copies on and watches them.

## Copy modes

Each network has its own mode, in `mc_networks.state_copy_mode`:

| Mode | What a client does |
|---|---|
| `off` | Keeps no copy. Every read goes over HTTP, as before. |
| `sync` | Keeps the copy in step and checks it against each pulse, but still reads over HTTP. Use it to watch for faults without risk. |
| `answer` | Keeps the copy in step and answers reads from it. In any doubt it reads over HTTP. |

The column default is `off`. In this mode, the relay skips the server and
group rows and sends no batches. Its pulse carries the history id, the
revision and the mode, but no checksum and no metrics.

For a network in mode `sync` or `answer`, the controller reads the whole
network for every pulse. Each pulse carries the checksum of that read, so a
client finds a copy that went wrong within one pulse, 5 seconds.

Each transaction that changes a network's servers, server groups or
persistent servers advances its revision once. The database records the
changed rows in `network_state_changes` only if a controller owns the
network or a ServerHost sent a heartbeat in the last minute. This keeps
changes available during a handover. Only the owner clears the log.

If changes went unrecorded, the next owner sends an empty batch at the
current revision in `sync` or `answer` mode. Clients behind that revision
reload over HTTP with reason `gap`.

Set a network's mode:

```sql
UPDATE mc_networks SET state_copy_mode = 'sync' WHERE id = '<network id>';
```

Read all modes:

```sql
SELECT state_copy_mode, count(*) FROM mc_networks GROUP BY state_copy_mode;
SELECT id, name, state_copy_mode FROM mc_networks WHERE state_copy_mode <> 'off';
```

A change reaches the clients with a pulse right after the controller's next
round, within about a second. No controller or client restart is needed.

### Start before the first pulse

Once the broker has accepted the batch and pulse subscriptions, Cloud API
sends `GET /v0/network-state`. The Controller reads the mode on the primary.
In `off`, it returns `204 No Content` and skips the snapshot. In `sync` and
`answer`, the snapshot carries `NetworkState.copy_mode` using the same enum
as the pulse. Only `answer` permits immediate local reads. If a pulse arrives
first, the client can use the normal pulse path and skip the startup request.

Early reads wait up to three seconds for initialization. After that, they
can use HTTP while the connection or snapshot load finishes.
If the client started in `off`, enabling copies later can add up to three
seconds before it requests the snapshot. This spreads the load across clients.

## Order to roll it out

Deploy the Controller to all replicas before releasing Cloud API. The client
needs the copy mode in every snapshot, including reloads.

1. Keep all networks `off` until every controller that authenticates NATS
   connections runs this release. Check that the owners clear their change logs.
2. Before enabling copies on a network, refresh its existing password
   connections across all brokers in small batches. Include detached servers.
   Verify that no connection authenticated before the upgrade remains for
   that network. Older grants allow publishing to the network's state
   subjects and do not expire. Only a new login applies the restriction.
3. Set one test network to `sync`. Check reload reasons and checksums
   through a controller handover while HTTP still serves reads.
4. Expand `sync` to the remaining networks after refreshing their connections.
   Enable `answer` one network at a time once the copies agree with HTTP.

## How to stop each part

| Part | How | Takes effect |
|---|---|---|
| Copies of one network | Set its mode to `off`. | Next round, about 1 s |
| Copies of all networks | Set every network's mode to `off`: `UPDATE mc_networks SET state_copy_mode = 'off';` | Next round, about 1 s |
| The relay's reading | The same statement: the relay reads no rows of a network in mode `off`. It still stores each owned network's head as relayed and empties its change log. | Next round, about 1 s |
| The revision triggers | Switch copies off first, then run the SQL under "Rollback". | At once |

## What to watch

- **Load reasons.** Each `GET /v0/network-state` request writes a JSON log
  line with the field `msg` set to `http_request` and the field `path` set to
  `/v0/network-state`. It has the field `state_load_reason` when the client
  sent one, or `unknown` for a value outside this list:
  - `start`: the client had no copy yet.
  - `gap`, `history`, `interruption`, `unreadable`: the client missed
    something and loads again. These are normal in small numbers.
  - `refresh`: the client's load every 25 to 35 minutes.
  - `no-revision`: a write response named no revision.
  - `checksum`: a copy differed from the controller. It must stay at zero,
    except during a controller rollout that changes how a row is built,
    or after a change that skipped the triggers.

  In the controller's logs, keep these lines and count them by
  `state_load_reason`.

## On call

In `answer`, a successful startup snapshot lets a client answer locally
for up to 15 seconds. Each pulse renews that time. If no pulse arrives
in time, reads use HTTP until the copy catches up. The relay retries a
failed step in the next round, every second. These are the relay's warning lines, with the field `network_id`
where the line is about one network. A fault that lasts logs one line a
minute, not one a round: `network state relay round failed` at most once a
minute, and `network state not relayed` at most once a minute per network.

| Log line | What failed | What clients see |
|---|---|---|
| `network state relay round failed` | The round's read of the database, so the whole round. | No batch and no pulse of any of the controller's networks until a round succeeds. |
| `network state not relayed` | One network's step: building its rows, publishing its batch, storing its relayed revision, loading its metrics or publishing its pulse. The error says which. | No pulse of that network in this round; the next round tries its whole step again, pulse included. |

If a batch exceeds the broker's payload limit, the relay sends an empty
batch at the latest revision. Clients behind that revision drop their copies
and reload over HTTP on the next pulse with reason `gap`. If the empty batch
also fails, the relay keeps the changes for the next round.

A network with a row that cannot be built is read in every round, about once
a second, and gets no pulse. Its clients read over HTTP 15 s after their last
pulse. The first round after the row is fixed sends the network its pulse.

Mode `off` checks nothing: the relay reads no rows of such a network, and
its pulses carry no checksum.

How far the relay is behind, per network. A few revisions for a second are
normal; a network without an owner falls behind until it is assigned:

```sql
SELECT n.id, n.name, n.state_copy_mode, n.assigned_controller_id,
       COALESCE(r.revision, 0) - COALESCE(l.relayed_revision, 0) AS revisions_behind
FROM mc_networks n
LEFT JOIN network_state_revisions r ON r.mc_network_id = n.id
LEFT JOIN network_state_relayed_revisions l ON l.mc_network_id = n.id
WHERE COALESCE(r.revision, 0) > COALESCE(l.relayed_revision, 0)
ORDER BY revisions_behind DESC;
```

How big the change log is, in all and by network:

```sql
SELECT count(*) AS entries,
       pg_size_pretty(pg_total_relation_size('network_state_changes')) AS size
FROM network_state_changes;
SELECT mc_network_id, count(*) AS entries
FROM network_state_changes GROUP BY mc_network_id ORDER BY entries DESC LIMIT 20;
```

Whether the revision triggers are on. Expect three rows, each with
`tgenabled` = `O`; `D` means the trigger is off:

```sql
SELECT tgname, tgenabled FROM pg_trigger WHERE tgname LIKE '%_network_state_change';
```

When `checksum` loads rise, a copy differed from the network. Find the
networks in the `checksum` request lines (field `network_id`), then:

1. If controllers of two releases run side by side and the new one builds
   a row differently, this is expected and ends with the rollout.
2. Check the triggers with the query above. A trigger that is off makes
   every write to its table a change without a revision.
3. Look for writes by hand or by a tool around that time on the named
   network, for example with `session_replication_role = replica`, which
   skips triggers.
4. Clients reload by themselves. If it goes on and you cannot find the
   cause, set the network to `sync` or `off`, so that no client answers from
   such a copy, and report the network and the client's version.

## A change that skipped the triggers

A write that skips the revision triggers, for example by hand with triggers
off, changes a network without a revision, so no batch carries it. The next
pulse, within 5 s, carries a checksum that differs from the clients' copies,
and they reload with reason `checksum`. If the replacement copy also
disagrees with the relay, the client uses HTTP and retries on the first
pulse after the delay. The delay starts at 5 seconds and doubles up to
30 seconds. A pulse that confirms the replacement resets the delay.

## Write rate

The writes of one network take their revisions one after the other, so they
commit one after the other. One network's write rate is limited to about one
divided by the commit time: on a test box, about 125 writes per second with
16 writers. Writes to different networks do not wait for each other.

## History id

The history id names one unbroken run of the primary database. A copy is only
valid within one history id. When the id changes, every client drops its copy
and reloads once.

Every primary restart, switchover and failover gives a new history id. So each
one makes all clients reload once. A controller restart does not.

## After a restore

If you restore a dump into a running database, restart the primary
afterwards. A restore into the running primary keeps the history id. Without
the restart, clients keep copies of the lost history until their next reload.

## Rollback

Switch copies off first, by setting every network to `off`:

```sql
UPDATE mc_networks SET state_copy_mode = 'off';
```

After you go back to a release without the relay, the triggers keep filling
the change log `network_state_changes`, and nothing empties it. Choose one:

- Run the down migration, from a checkout of this release:

  ```sh
  dbmate --url "$DATABASE_URL" --no-dump-schema --migrations-dir db/migrations rollback
  ```

  It undoes the latest migration, so it is right only while
  `20261117120000_add_network_state_revisions` is the latest one applied. It
  removes the triggers, the revision tables and the `state_copy_mode` column.

- Or switch the three triggers off and empty the log:

  ```sql
  ALTER TABLE servers DISABLE TRIGGER servers_network_state_change;
  ALTER TABLE server_groups DISABLE TRIGGER server_groups_network_state_change;
  ALTER TABLE persistent_servers DISABLE TRIGGER persistent_servers_network_state_change;
  TRUNCATE network_state_changes;
  ```

  To go forward again, enable them with `ENABLE TRIGGER` before you set any
  network to `sync`.
