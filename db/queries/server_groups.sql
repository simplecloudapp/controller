-- name: GetServerGroupsForNetwork :many
SELECT * FROM server_groups
WHERE mc_network_id = $1
ORDER BY name;

-- name: GetServerGroupsForNetworks :many
SELECT * FROM server_groups
WHERE mc_network_id = ANY($1::UUID[])
ORDER BY mc_network_id, name;

-- name: GetServerGroupByNetworkAndName :one
SELECT * FROM server_groups
WHERE mc_network_id = sqlc.arg(mc_network_id)
  AND lower(name) = lower(sqlc.arg(name)::TEXT)
    LIMIT 1;

-- name: GetServerGroupsByType :many
SELECT * FROM server_groups
WHERE mc_network_id = $1
  AND type = $2
ORDER BY name;

-- name: GetServerGroupsByNetworksAndType :many
SELECT * FROM server_groups
WHERE mc_network_id = ANY($1::UUID[])
  AND type = $2
ORDER BY mc_network_id, name;

-- name: CreateServerGroup :one
INSERT INTO server_groups (
    mc_network_id,
    name,
    type,
    min_memory,
    max_memory,
    max_players,
    priority,
    tags,
    properties,
    deployment_strategy,
    deployment_config,
    scaling_config,
    workflows_config,
    source_type,
    blueprint_id,
    image,
    active
) VALUES (
             $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17
         ) RETURNING *;

-- name: GetServerGroup :one
SELECT * FROM server_groups
WHERE id = $1;

-- name: GetServerGroupByIDAndNetwork :one
SELECT * FROM server_groups
WHERE id = $1
  AND mc_network_id = $2;

-- name: ListServerGroupsByNetwork :many
SELECT * FROM server_groups
WHERE mc_network_id = $1
ORDER BY created_at DESC;

-- name: ListServerGroupsByNetworkFilteredIDs :many
SELECT * FROM server_groups
WHERE mc_network_id = $1
  AND id = ANY($2::UUID[])
ORDER BY created_at DESC;

-- name: ListServerGroupsByNetworkAndActive :many
SELECT * FROM server_groups
WHERE mc_network_id = $1
  AND active = $2
ORDER BY created_at DESC;

-- name: ListServerGroupsByNetworkAndActiveFilteredIDs :many
SELECT * FROM server_groups
WHERE mc_network_id = $1
  AND active = $2
  AND id = ANY($3::UUID[])
ORDER BY created_at DESC;

-- name: ListServerGroupsWithFilters :many
SELECT * FROM server_groups
WHERE mc_network_id = sqlc.arg(network_id)
  AND (COALESCE(cardinality(sqlc.arg(server_group_ids)::UUID[]), 0) = 0 OR id = ANY(sqlc.arg(server_group_ids)::UUID[]))
  AND (COALESCE(cardinality(sqlc.arg(names)::TEXT[]), 0) = 0 OR name = ANY(sqlc.arg(names)::TEXT[]))
  AND (COALESCE(cardinality(sqlc.arg(types)::TEXT[]), 0) = 0 OR type = ANY(sqlc.arg(types)::TEXT[]))
  AND (COALESCE(cardinality(sqlc.arg(tags)::TEXT[]), 0) = 0 OR tags && sqlc.arg(tags)::TEXT[])
  AND (NOT sqlc.arg(active_set)::BOOL OR active = sqlc.arg(active)::BOOL)
  AND (COALESCE(cardinality(sqlc.arg(source_types)::TEXT[]), 0) = 0 OR source_type = ANY(sqlc.arg(source_types)::TEXT[]))
  AND (COALESCE(cardinality(sqlc.arg(blueprint_ids)::UUID[]), 0) = 0 OR blueprint_id = ANY(sqlc.arg(blueprint_ids)::UUID[]))
  AND (sqlc.arg(allow_all)::BOOL OR id = ANY(sqlc.arg(allowed_ids)::UUID[]))
ORDER BY created_at DESC, id
LIMIT CASE WHEN sqlc.arg(limit_enabled)::BOOL THEN sqlc.arg(page_limit)::INT END
OFFSET sqlc.arg(page_offset)::INT;

-- name: UpdateServerGroup :one
UPDATE server_groups
SET
    name = $2,
    type = $3,
    min_memory = $4,
    max_memory = $5,
    max_players = $6,
    priority = COALESCE($7, priority),
    tags = $8,
    properties = $9,
    deployment_strategy = $10,
    deployment_config = $11,
    scaling_config = $12,
    workflows_config = $13,
    source_type = $14,
    blueprint_id = $15,
    image = $16,
    active = $17,
    updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: UpdateServerGroupByNetwork :one
UPDATE server_groups
SET
    name = $3,
    type = $4,
    min_memory = $5,
    max_memory = $6,
    max_players = $7,
    priority = COALESCE($8, priority),
    tags = $9,
    properties = $10,
    deployment_strategy = $11,
    deployment_config = $12,
    scaling_config = $13,
    workflows_config = $14,
    source_type = $15,
    blueprint_id = $16,
    image = $17,
    active = $18,
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: PatchServerGroup :one
UPDATE server_groups
SET
    name = COALESCE($2, name),
    type = COALESCE($3, type),
    min_memory = COALESCE($4, min_memory),
    max_memory = COALESCE($5, max_memory),
    max_players = COALESCE($6, max_players),
    priority = COALESCE($7, priority),
    tags = COALESCE($8, tags),
    properties = COALESCE($9, properties),
    deployment_strategy = COALESCE($10, deployment_strategy),
    deployment_config = COALESCE($11, deployment_config),
    scaling_config = COALESCE($12, scaling_config),
    workflows_config = COALESCE($13, workflows_config),
    source_type = COALESCE($14, source_type),
    blueprint_id = $15,
    image = $16,
    active = COALESCE($17, active),
    updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: PatchServerGroupByNetwork :one
UPDATE server_groups
SET
    name = COALESCE($3, name),
    type = COALESCE($4, type),
    min_memory = COALESCE($5, min_memory),
    max_memory = COALESCE($6, max_memory),
    max_players = COALESCE($7, max_players),
    priority = COALESCE($8, priority),
    tags = COALESCE($9, tags),
    properties = COALESCE($10, properties),
    deployment_strategy = COALESCE($11, deployment_strategy),
    deployment_config = COALESCE($12, deployment_config),
    scaling_config = COALESCE($13, scaling_config),
    workflows_config = COALESCE($14, workflows_config),
    source_type = COALESCE($15, source_type),
    blueprint_id = $16,
    image = $17,
    active = COALESCE($18, active),
    updated_at = sqlc.arg(updated_at)
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: UpdateServerGroupActive :exec
UPDATE server_groups
SET active = $2,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdateServerGroupActiveByNetwork :exec
UPDATE server_groups
SET active = $3,
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2;

-- name: DeleteServerGroup :exec
DELETE FROM server_groups
WHERE id = $1;

-- name: DeleteServerGroupByNetwork :exec
DELETE FROM server_groups
WHERE id = $1
  AND mc_network_id = $2;

-- name: GetServerGroupTotalUsage :one
SELECT COUNT(*) as total_usage
FROM servers
WHERE server_group_id = $1;

-- name: GetServerGroupTotalUsageByNetwork :one
SELECT COUNT(*) as total_usage
FROM servers
WHERE server_group_id = $1
  AND mc_network_id = $2;

-- name: GetServerGroupStats :many
SELECT server_group_id, state, COUNT(*) as count
FROM servers
WHERE server_group_id = ANY($1::UUID[])
GROUP BY server_group_id, state;

-- name: GetServerGroupStatsByNetwork :many
SELECT server_group_id, state, COUNT(*) as count
FROM servers
WHERE server_group_id = ANY($1::UUID[])
  AND mc_network_id = $2
GROUP BY server_group_id, state;

-- name: GetRunningServersByGroups :many
SELECT id, server_group_id
FROM servers
WHERE server_group_id = ANY($1::UUID[])
  AND state IN ('AVAILABLE', 'INGAME');

-- name: GetRunningServersByGroupsByNetwork :many
SELECT id, server_group_id
FROM servers
WHERE server_group_id = ANY($1::UUID[])
  AND mc_network_id = $2
  AND state IN ('AVAILABLE', 'INGAME');

-- name: GetServerGroupByIDAndNetworkForUpdate :one
SELECT * FROM server_groups
WHERE id = $1 AND mc_network_id = $2
FOR UPDATE;

-- name: UpdateServerGroupPropertiesByNetwork :one
UPDATE server_groups
SET properties = $3, updated_at = NOW()
WHERE id = $1 AND mc_network_id = $2
RETURNING *;
