-- name: GetServerGroupForConversion :one
SELECT * FROM server_groups
WHERE id = $1 AND mc_network_id = $2
FOR UPDATE;

-- name: GetGroupConversionBlockers :one
SELECT
    EXISTS(SELECT 1 FROM servers b WHERE b.mc_network_id = sqlc.arg(network_id)::uuid AND b.server_group_id = sqlc.arg(group_id)::uuid) AS servers,
    EXISTS(SELECT 1 FROM manual_server_starts b WHERE b.mc_network_id = sqlc.arg(network_id)::uuid AND b.server_group_id = sqlc.arg(group_id)::uuid) AS queued_starts,
    EXISTS(SELECT 1 FROM rolling_restarts b WHERE b.mc_network_id = sqlc.arg(network_id)::uuid AND b.server_group_id = sqlc.arg(group_id)::uuid) AS rolling_restart;

-- name: HasPersistentConversionServers :one
SELECT EXISTS(SELECT 1 FROM servers WHERE mc_network_id = $1 AND persistent_server_id = $2);

-- name: MoveGroupToPersistentPlugins :exec
UPDATE plugin_assignments
SET server_group_id = NULL, persistent_server_id = sqlc.arg(target_id), updated_at = NOW()
WHERE mc_network_id = sqlc.arg(network_id) AND server_group_id = sqlc.arg(source_id);

-- name: MoveGroupToPersistentCollections :exec
UPDATE plugin_collection_assignments
SET server_group_id = NULL, persistent_server_id = sqlc.arg(target_id), updated_at = NOW()
WHERE mc_network_id = sqlc.arg(network_id) AND server_group_id = sqlc.arg(source_id);

-- name: MovePersistentToGroupPlugins :exec
UPDATE plugin_assignments
SET persistent_server_id = NULL, server_group_id = sqlc.arg(target_id), updated_at = NOW()
WHERE mc_network_id = sqlc.arg(network_id) AND persistent_server_id = sqlc.arg(source_id);

-- name: MovePersistentToGroupCollections :exec
UPDATE plugin_collection_assignments
SET persistent_server_id = NULL, server_group_id = sqlc.arg(target_id), updated_at = NOW()
WHERE mc_network_id = sqlc.arg(network_id) AND persistent_server_id = sqlc.arg(source_id);

