# Proxy Presence Responder

## Context

The controller tracks which players are online via Valkey (cache) and PostgreSQL (sessions). This state can drift from reality when:

- **Valkey goes down**: All cached presence data is lost. The controller no longer knows who is online, but players are still connected to proxies.
- **Controller restarts**: In-memory state is gone; the database has sessions but the cache is empty.
- **Login/disconnect events are missed**: NATS message delivery is at-most-once. A dropped login event means the controller never learns about a player; a dropped disconnect means a ghost entry persists indefinitely.

Without correction, this drift causes real problems: player counts are wrong, players can't be found for server transfers, and ghost entries block legitimate logins.

## What the controller already does

The controller runs a **presence reconciler** (`internal/presence/executor.go`) once a minute. For each network assigned to it, it:

1. Finds all active proxy servers.
2. Sends a `PresenceCompareRequest` to each proxy via NATS (`{networkID}.server.{serverID}.presence.compare`) containing an FNV-32a hash of the players the controller believes are on that proxy.
3. If the proxy responds with `match: false` and a full player snapshot, the controller diffs local vs remote state:
   - **Player on proxy but not in controller** -> reconcile login (create cache entry + DB session).
   - **Player in controller but not on proxy** -> force disconnect (clean up cache + close DB session).
   - **Both agree** -> refresh the cache entry with the proxy's authoritative data.

This makes the proxy the source of truth. The controller self-heals within one reconciliation cycle after state loss, as long as the proxy answers. A player who is in neither the cache nor any proxy snapshot is not repaired this way; see [valkey-cache-audit.md](valkey-cache-audit.md), finding 3.

## What the proxy needs to implement

The proxy must subscribe to the NATS subject and respond to compare requests.

### NATS subscription

Subscribe to: `{networkID}.server.{serverID}.presence.compare`

The proxy should subscribe when it starts and unsubscribe on shutdown.

### Request handling

On receiving a `PresenceCompareRequest`:

1. **Compute the local hash** of all players currently connected to this proxy using the same algorithm the controller uses:
   - For each connected player, build a canonical record: `playerID + \x1f + connectedServerName` (unit separator between fields).
   - Sort all records lexicographically.
   - Feed them sequentially into an FNV-32a hash.
   - Empty player list = hash `0`.

2. **Compare** the computed hash with `request.hash`.

3. **Respond** with a `ProxyPresenceCompareResponse`:
   - If hashes match: `{ match: true }` (no player list needed).
   - If hashes differ: `{ match: false, players: [...] }` with a `ProxyPresencePlayerSnapshot` for every connected player.

### ProxyPresencePlayerSnapshot fields

| Field | Description |
|-------|-------------|
| `player_id` | Minecraft UUID of the player |
| `name` | Current player name |
| `display_name` | Display name (may differ from name) |
| `connected_server_name` | Backend server the player is currently on |
| `connected_proxy_name` | This proxy's name |
| `login_timestamp_unix_millis` | When the player connected (millisecond Unix timestamp) |
| `client_language` | Client locale (e.g. `en_US`) |
| `client_version` | Protocol version number |
| `online_mode` | Whether the player authenticated with Mojang |
| `session_id` | Session UUID if the proxy tracks one, otherwise empty |

### Hash algorithm reference (Go)

```go
func computeHash(players []Player) uint32 {
    if len(players) == 0 {
        return 0
    }
    records := make([]string, 0, len(players))
    for _, p := range players {
        records = append(records, p.PlayerID + "\x1f" + p.ConnectedServerName)
    }
    sort.Strings(records)
    h := fnv.New32a()
    for _, r := range records {
        h.Write([]byte(r))
    }
    return h.Sum32()
}
```

The hash only includes `playerID` and `connectedServerName` because these are the fields that matter for correctness. Other fields (name, display name, etc.) changing does not constitute a drift that needs reconciliation.

### Timing

The controller sends one compare request per proxy every minute. The proxy has 10 seconds to respond. A failed or timed-out compare is logged as a warning and the controller skips that proxy for the next 15 minutes; other proxies are still reconciled.

### Proto definitions

The messages are defined in `simplecloud/controller/v2/controller_internal_server_requests.proto` and published to the Buf registry.
