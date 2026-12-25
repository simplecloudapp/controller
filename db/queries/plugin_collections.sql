-- name: GetPluginCollectionByIDAndNetwork :one
SELECT * FROM plugin_collections
WHERE id = $1
  AND mc_network_id = $2;

-- name: GetPluginCollectionByIDAndNetworkForUpdate :one
SELECT * FROM plugin_collections
WHERE id = $1
  AND mc_network_id = $2
FOR UPDATE;

-- name: CreatePluginCollection :one
INSERT INTO plugin_collections (mc_network_id, name)
VALUES ($1, $2)
RETURNING *;

-- name: UpdatePluginCollectionByNetwork :one
UPDATE plugin_collections
SET name = $3, updated_at = now()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: DeletePluginCollectionByNetwork :exec
DELETE FROM plugin_collections
WHERE id = $1
  AND mc_network_id = $2;

-- name: ListPluginCollectionsForNetwork :many
SELECT * FROM plugin_collections
WHERE mc_network_id = $1
ORDER BY name;

-- name: GetPluginCollectionPluginByIDAndNetwork :one
SELECT * FROM plugin_collection_plugins
WHERE id = $1
  AND mc_network_id = $2;

-- name: GetPluginCollectionPluginByIDAndNetworkForUpdate :one
SELECT * FROM plugin_collection_plugins
WHERE id = $1
  AND mc_network_id = $2
FOR UPDATE;

-- name: CreatePluginCollectionPlugin :one
INSERT INTO plugin_collection_plugins (mc_network_id, plugin_collection_id, plugin_id, version, required)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: DeletePluginCollectionPluginByNetwork :exec
DELETE FROM plugin_collection_plugins
WHERE id = $1
  AND mc_network_id = $2;

-- name: ListPluginCollectionPluginsWithDetailsForCollectionByNetwork :many
SELECT
    pcp.id,
    pcp.mc_network_id,
    pcp.plugin_collection_id,
    pcp.plugin_id,
    pcp.version,
    pcp.required,
    pcp.created_at,
    pcp.updated_at,
    p.name AS plugin_name,
    p.source_type,
    p.source_value
FROM plugin_collection_plugins pcp
JOIN plugins p ON pcp.plugin_id = p.id
WHERE pcp.plugin_collection_id = $1
  AND pcp.mc_network_id = $2
ORDER BY p.name, p.id;

-- name: GetPluginCollectionAssignmentByIDAndNetwork :one
SELECT * FROM plugin_collection_assignments
WHERE id = $1
  AND mc_network_id = $2;

-- name: GetPluginCollectionAssignmentByIDAndNetworkForUpdate :one
SELECT * FROM plugin_collection_assignments
WHERE id = $1
  AND mc_network_id = $2
FOR UPDATE;

-- name: CreatePluginCollectionAssignment :one
INSERT INTO plugin_collection_assignments (mc_network_id, plugin_collection_id, server_group_id, persistent_server_id)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: CreatePluginCollectionAssignmentIfNotExists :many
INSERT INTO plugin_collection_assignments (mc_network_id, plugin_collection_id, server_group_id, persistent_server_id)
VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING
RETURNING *;

-- name: DeletePluginCollectionAssignmentByNetwork :exec
DELETE FROM plugin_collection_assignments
WHERE id = $1
  AND mc_network_id = $2;

-- name: DeletePluginCollectionAssignmentsForServerGroupByNetwork :exec
DELETE FROM plugin_collection_assignments
WHERE server_group_id = $1
  AND mc_network_id = $2;

-- name: DeletePluginCollectionAssignmentsForPersistentServerByNetwork :exec
DELETE FROM plugin_collection_assignments
WHERE persistent_server_id = $1
  AND mc_network_id = $2;

-- name: ListPluginCollectionAssignmentsWithDetailsForNetwork :many
SELECT
    pca.id,
    pca.mc_network_id,
    pca.plugin_collection_id,
    pca.server_group_id,
    pca.persistent_server_id,
    pca.created_at,
    pca.updated_at,
    pc.name AS plugin_collection_name
FROM plugin_collection_assignments pca
JOIN plugin_collections pc ON pca.plugin_collection_id = pc.id
WHERE pca.mc_network_id = $1
ORDER BY pc.name, pca.created_at, pca.id;

-- name: GetPluginCollectionAssignmentsForServerGroupByNetwork :many
SELECT
    pca.id,
    pca.mc_network_id,
    pca.plugin_collection_id,
    pca.server_group_id,
    pca.persistent_server_id,
    pca.created_at,
    pca.updated_at,
    pc.name AS plugin_collection_name
FROM plugin_collection_assignments pca
JOIN plugin_collections pc ON pca.plugin_collection_id = pc.id
WHERE pca.server_group_id = $1
  AND pca.mc_network_id = $2
ORDER BY pc.name, pca.created_at;

-- name: GetPluginCollectionAssignmentsForPersistentServerByNetwork :many
SELECT
    pca.id,
    pca.mc_network_id,
    pca.plugin_collection_id,
    pca.server_group_id,
    pca.persistent_server_id,
    pca.created_at,
    pca.updated_at,
    pc.name AS plugin_collection_name
FROM plugin_collection_assignments pca
JOIN plugin_collections pc ON pca.plugin_collection_id = pc.id
WHERE pca.persistent_server_id = $1
  AND pca.mc_network_id = $2
ORDER BY pc.name, pca.created_at;
