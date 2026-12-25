-- name: GetPluginAssignmentsForNetworks :many
SELECT * FROM plugin_assignments
WHERE mc_network_id = ANY($1::UUID[])
ORDER BY mc_network_id, created_at, id;

-- name: GetPluginAssignmentsWithPluginDetailsForServerGroup :many
SELECT
    pa.id,
    pa.mc_network_id,
    pa.plugin_id,
    pa.server_group_id,
    pa.persistent_server_id,
    pa.version,
    pa.required,
    pa.created_at,
    pa.updated_at,
    p.name as plugin_name,
    p.source_type,
    p.source_value
FROM plugin_assignments pa
JOIN plugins p ON pa.plugin_id = p.id
WHERE pa.server_group_id = $1
ORDER BY pa.created_at, pa.id;

-- name: GetPluginAssignmentsWithPluginDetailsForServerGroupByNetwork :many
SELECT
    pa.id,
    pa.mc_network_id,
    pa.plugin_id,
    pa.server_group_id,
    pa.persistent_server_id,
    pa.version,
    pa.required,
    pa.created_at,
    pa.updated_at,
    p.name as plugin_name,
    p.source_type,
    p.source_value
FROM plugin_assignments pa
JOIN plugins p ON pa.plugin_id = p.id
WHERE pa.server_group_id = $1
  AND pa.mc_network_id = $2
ORDER BY pa.created_at, pa.id;

-- name: GetPluginAssignmentsWithPluginDetailsForPersistentServer :many
SELECT
    pa.id,
    pa.mc_network_id,
    pa.plugin_id,
    pa.server_group_id,
    pa.persistent_server_id,
    pa.version,
    pa.required,
    pa.created_at,
    pa.updated_at,
    p.name as plugin_name,
    p.source_type,
    p.source_value
FROM plugin_assignments pa
JOIN plugins p ON pa.plugin_id = p.id
WHERE pa.persistent_server_id = $1
ORDER BY pa.created_at, pa.id;

-- name: GetPluginAssignmentsWithPluginDetailsForPersistentServerByNetwork :many
SELECT
    pa.id,
    pa.mc_network_id,
    pa.plugin_id,
    pa.server_group_id,
    pa.persistent_server_id,
    pa.version,
    pa.required,
    pa.created_at,
    pa.updated_at,
    p.name as plugin_name,
    p.source_type,
    p.source_value
FROM plugin_assignments pa
JOIN plugins p ON pa.plugin_id = p.id
WHERE pa.persistent_server_id = $1
  AND pa.mc_network_id = $2
ORDER BY pa.created_at, pa.id;

-- name: GetPluginAssignmentByIDAndNetwork :one
SELECT * FROM plugin_assignments
WHERE id = $1
  AND mc_network_id = $2;

-- name: GetPluginAssignmentByIDAndNetworkForUpdate :one
SELECT * FROM plugin_assignments
WHERE id = $1
  AND mc_network_id = $2
FOR UPDATE;

-- name: UpdatePluginAssignmentByNetwork :one
UPDATE plugin_assignments
SET plugin_id = $3,
    version = $4,
    required = $5,
    updated_at = now()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: AcquirePluginTargetAdvisoryLock :exec
SELECT pg_advisory_xact_lock(hashtextextended(
    sqlc.arg(network_id)::uuid::text || ':' || sqlc.arg(target_type)::text || ':' || sqlc.arg(target_id)::uuid::text,
    0
));

-- name: CreatePluginAssignment :one
INSERT INTO plugin_assignments (mc_network_id, plugin_id, server_group_id, persistent_server_id, version, required)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: CreatePluginAssignmentIfNotExists :many
INSERT INTO plugin_assignments (mc_network_id, plugin_id, server_group_id, persistent_server_id, version, required)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT DO NOTHING
RETURNING *;

-- name: DeletePluginAssignment :exec
DELETE FROM plugin_assignments WHERE id = $1;

-- name: DeletePluginAssignmentByNetwork :exec
DELETE FROM plugin_assignments
WHERE id = $1
  AND mc_network_id = $2;

-- name: BulkDeletePluginAssignmentsByNetwork :many
DELETE FROM plugin_assignments
WHERE id = ANY($1::UUID[])
  AND mc_network_id = $2
RETURNING *;

-- name: DeletePluginAssignmentsForServerGroup :exec
DELETE FROM plugin_assignments WHERE server_group_id = $1;

-- name: DeletePluginAssignmentsForServerGroupByNetwork :exec
DELETE FROM plugin_assignments
WHERE server_group_id = $1
  AND mc_network_id = $2;

-- name: DeletePluginAssignmentsForPersistentServer :exec
DELETE FROM plugin_assignments WHERE persistent_server_id = $1;

-- name: DeletePluginAssignmentsForPersistentServerByNetwork :exec
DELETE FROM plugin_assignments
WHERE persistent_server_id = $1
  AND mc_network_id = $2;

-- name: ListPluginAssignmentsWithDetailsForNetwork :many
SELECT
    pa.id,
    pa.mc_network_id,
    pa.plugin_id,
    pa.server_group_id,
    pa.persistent_server_id,
    pa.version,
    pa.required,
    pa.created_at,
    pa.updated_at,
    p.name as plugin_name,
    p.source_type,
    p.source_value
FROM plugin_assignments pa
JOIN plugins p ON pa.plugin_id = p.id
WHERE pa.mc_network_id = $1
ORDER BY pa.created_at, pa.id;
