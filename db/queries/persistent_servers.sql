-- name: GetPersistentServersForNetwork :many
SELECT * FROM persistent_servers
WHERE mc_network_id = $1
ORDER BY name;

-- name: GetPersistentServersForNetworks :many
SELECT * FROM persistent_servers
WHERE mc_network_id = ANY($1::UUID[])
ORDER BY mc_network_id, name;

-- name: GetPersistentServersByType :many
SELECT * FROM persistent_servers
WHERE mc_network_id = $1
  AND type = $2
ORDER BY name;

-- name: GetPersistentServerByName :one
SELECT * FROM persistent_servers
WHERE mc_network_id = sqlc.arg(mc_network_id)
  AND lower(name) = lower(sqlc.arg(name)::TEXT)
    LIMIT 1;

-- name: GetPersistentServerByUniqueId :one
SELECT * FROM persistent_servers
WHERE id = $1
    LIMIT 1;

-- name: GetPersistentServerByUniqueIdAndNetwork :one
SELECT * FROM persistent_servers
WHERE id = $1
  AND mc_network_id = $2
LIMIT 1;

-- name: GetPersistentServerByUniqueIdAndNetworkForUpdate :one
SELECT * FROM persistent_servers
WHERE id = $1
  AND mc_network_id = $2
LIMIT 1
FOR UPDATE;

-- name: GetPersistentServersForServerHost :many
SELECT * FROM persistent_servers
WHERE serverhost_id = $1
ORDER BY name;

-- name: GetActivePersistentServersForServerHost :many
SELECT * FROM persistent_servers
WHERE serverhost_id = $1
  AND active = true
ORDER BY name;

-- name: GetPersistentServersWithBlueprint :many
SELECT * FROM persistent_servers
WHERE blueprint_id = $1
ORDER BY name;

-- name: CreatePersistentServer :one
INSERT INTO persistent_servers (
    mc_network_id,
    name,
    type,
    min_memory,
    max_memory,
    max_players,
    priority,
    tags,
    properties,
    serverhost_id,
    workflows_config,
    source_type,
    blueprint_id,
    image,
    active
) VALUES (
             $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15
         ) RETURNING *;

-- name: DeletePersistentServer :exec
DELETE FROM persistent_servers
WHERE id = $1;

-- name: DeletePersistentServerByNetwork :execrows
DELETE FROM persistent_servers
WHERE id = $1
  AND mc_network_id = $2;

-- name: UpdatePersistentServerActive :exec
UPDATE persistent_servers
SET active = $2,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdatePersistentServerName :exec
UPDATE persistent_servers
SET name = $2,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdatePersistentServerType :exec
UPDATE persistent_servers
SET type = $2,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdatePersistentServerMemory :exec
UPDATE persistent_servers
SET min_memory = $2,
    max_memory = $3,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdatePersistentServerMaxPlayers :exec
UPDATE persistent_servers
SET max_players = $2,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdatePersistentServerTags :exec
UPDATE persistent_servers
SET tags = $2,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdatePersistentServerProperties :exec
UPDATE persistent_servers
SET properties = $2,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdatePersistentServerPropertiesByNetwork :execrows
UPDATE persistent_servers
SET properties = $3,
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2;

-- name: UpdatePersistentServerHost :exec
UPDATE persistent_servers
SET serverhost_id = $2,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdatePersistentServerWorkflowsConfig :exec
UPDATE persistent_servers
SET workflows_config = $2,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdatePersistentServerSource :exec
UPDATE persistent_servers
SET source_type = $2,
    blueprint_id = $3,
    image = $4,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdatePersistentServerBlueprint :exec
UPDATE persistent_servers
SET blueprint_id = $2,
    updated_at = NOW()
WHERE id = $1
  AND source_type = 'blueprint';

-- name: UpdatePersistentServerImage :exec
UPDATE persistent_servers
SET image = $2,
    updated_at = NOW()
WHERE id = $1
  AND source_type = 'image';

-- name: UpdatePersistentServer :one
UPDATE persistent_servers
SET
    name = $2,
    type = $3,
    min_memory = $4,
    max_memory = $5,
    max_players = $6,
    priority = $7,
    tags = $8,
    properties = $9,
    serverhost_id = $10,
    workflows_config = $11,
    source_type = $12,
    blueprint_id = $13,
    image = $14,
    active = $15,
    updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: UpdatePersistentServerByNetwork :one
UPDATE persistent_servers
SET
    name = $3,
    type = $4,
    min_memory = $5,
    max_memory = $6,
    max_players = $7,
    priority = $8,
    tags = $9,
    properties = $10,
    serverhost_id = $11,
    workflows_config = $12,
    source_type = $13,
    blueprint_id = $14,
    image = $15,
    active = $16,
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: PatchPersistentServer :one
UPDATE persistent_servers
SET
    name = COALESCE($2, name),
    type = COALESCE($3, type),
    min_memory = COALESCE($4, min_memory),
    max_memory = COALESCE($5, max_memory),
    max_players = COALESCE($6, max_players),
    priority = COALESCE($7, priority),
    tags = COALESCE($8, tags),
    properties = COALESCE($9, properties),
    serverhost_id = $10,
    workflows_config = COALESCE($11, workflows_config),
    source_type = COALESCE($12, source_type),
    blueprint_id = $13,
    image = $14,
    active = COALESCE($15, active),
    updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: PatchPersistentServerByNetwork :one
UPDATE persistent_servers
SET
    name = COALESCE($3, name),
    type = COALESCE($4, type),
    min_memory = COALESCE($5, min_memory),
    max_memory = COALESCE($6, max_memory),
    max_players = COALESCE($7, max_players),
    priority = COALESCE($8, priority),
    tags = COALESCE($9, tags),
    properties = COALESCE($10, properties),
    serverhost_id = $11,
    workflows_config = COALESCE($12, workflows_config),
    source_type = COALESCE($13, source_type),
    blueprint_id = $14,
    image = $15,
    active = COALESCE($16, active),
    updated_at = sqlc.arg(updated_at)
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: ListPersistentServersByNetwork :many
SELECT * FROM persistent_servers
WHERE mc_network_id = $1
ORDER BY created_at DESC;

-- name: ListPersistentServersByNetworkFilteredIDs :many
SELECT * FROM persistent_servers
WHERE mc_network_id = $1
  AND id = ANY($2::UUID[])
ORDER BY created_at DESC;

-- name: ListPersistentServersWithFilters :many
SELECT * FROM persistent_servers
WHERE mc_network_id = sqlc.arg(network_id)
  AND (COALESCE(cardinality(sqlc.arg(persistent_server_ids)::UUID[]), 0) = 0 OR id = ANY(sqlc.arg(persistent_server_ids)::UUID[]))
  AND (COALESCE(cardinality(sqlc.arg(names)::TEXT[]), 0) = 0 OR name = ANY(sqlc.arg(names)::TEXT[]))
  AND (COALESCE(cardinality(sqlc.arg(types)::TEXT[]), 0) = 0 OR type = ANY(sqlc.arg(types)::TEXT[]))
  AND (COALESCE(cardinality(sqlc.arg(tags)::TEXT[]), 0) = 0 OR tags && sqlc.arg(tags)::TEXT[])
  AND (NOT sqlc.arg(active_set)::BOOL OR active = sqlc.arg(active)::BOOL)
  AND (COALESCE(cardinality(sqlc.arg(source_types)::TEXT[]), 0) = 0 OR source_type = ANY(sqlc.arg(source_types)::TEXT[]))
  AND (COALESCE(cardinality(sqlc.arg(blueprint_ids)::UUID[]), 0) = 0 OR blueprint_id = ANY(sqlc.arg(blueprint_ids)::UUID[]))
  AND (COALESCE(cardinality(sqlc.arg(serverhost_ids)::UUID[]), 0) = 0 OR serverhost_id = ANY(sqlc.arg(serverhost_ids)::UUID[]))
  AND (sqlc.arg(allow_all)::BOOL OR id = ANY(sqlc.arg(allowed_ids)::UUID[]))
ORDER BY created_at DESC, id
LIMIT CASE WHEN sqlc.arg(limit_enabled)::BOOL THEN sqlc.arg(page_limit)::INT END
OFFSET sqlc.arg(page_offset)::INT;
