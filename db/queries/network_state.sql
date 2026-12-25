-- name: GetNetworkStateHistoryID :one
SELECT network_state_history_id()::bigint AS history_id;

-- name: GetNetworkStateHead :one
SELECT
    network_state_history_id()::bigint AS history_id,
    COALESCE(
        (SELECT revision FROM network_state_revisions WHERE mc_network_id = $1),
        0
    )::bigint AS revision;

-- name: ListNetworkStateRevisionsForController :many
SELECT
    n.id AS mc_network_id,
    COALESCE(r.revision, 0)::bigint AS revision,
    COALESCE(l.relayed_revision, 0)::bigint AS relayed_revision,
    n.state_copy_mode
FROM mc_networks n
LEFT JOIN network_state_revisions r ON r.mc_network_id = n.id
LEFT JOIN network_state_relayed_revisions l ON l.mc_network_id = n.id
WHERE n.assigned_controller_id = $1
ORDER BY n.id;

-- name: ListNetworkStateChangesAfter :many
SELECT revision, entity_kind, entity_id
FROM network_state_changes
WHERE mc_network_id = sqlc.arg(mc_network_id)
  AND revision > sqlc.arg(after_revision)::bigint
ORDER BY revision, entity_kind, entity_id;

-- name: StoreNetworkStateRelayedRevision :exec
-- Stores nothing unless the history id is still the one the round read: after
-- a failover, the batch's revision can be above the new primary's
-- counter, and storing it would leave the new history's changes up to it
-- unrelayed. Without a proposed row, neither the insert nor the update runs.
-- The relayed revision only goes up: a former owner that relays the same
-- range again must not move it back.
INSERT INTO network_state_relayed_revisions AS stored (mc_network_id, relayed_revision)
SELECT sqlc.arg(mc_network_id)::uuid, sqlc.arg(relayed_revision)::bigint
WHERE network_state_history_id() = sqlc.arg(round_history_id)::bigint
ON CONFLICT (mc_network_id) DO UPDATE
    SET relayed_revision = EXCLUDED.relayed_revision
    WHERE stored.relayed_revision < EXCLUDED.relayed_revision;

-- name: DeleteRelayedNetworkStateChanges :exec
DELETE FROM network_state_changes c
USING network_state_relayed_revisions r
WHERE c.mc_network_id = $1
  AND r.mc_network_id = c.mc_network_id
  AND c.revision <= r.relayed_revision;

-- name: ListNetworkStateServers :many
SELECT * FROM servers
WHERE mc_network_id = ANY(sqlc.arg(network_ids)::uuid[])
ORDER BY mc_network_id, id;

-- name: ListNetworkStateServerGroups :many
SELECT * FROM server_groups
WHERE mc_network_id = ANY(sqlc.arg(network_ids)::uuid[])
ORDER BY mc_network_id, id;

-- name: ListNetworkStatePersistentServers :many
SELECT * FROM persistent_servers
WHERE mc_network_id = ANY(sqlc.arg(network_ids)::uuid[])
ORDER BY mc_network_id, id;
