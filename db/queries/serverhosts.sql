-- name: RegisterServerhost :one
INSERT INTO serverhosts (host_name, mc_network_id, maximum_memory, serverhost_gateway_slug)
VALUES ($1, $2, $3, replace(gen_random_uuid()::text, '-', ''))
    RETURNING *;

-- name: GetServerhostByID :one
SELECT * FROM serverhosts WHERE id = $1;

-- name: GetServerhostByIDAndNetwork :one
SELECT * FROM serverhosts WHERE id = $1 AND mc_network_id = $2;

-- name: GetServerhostByIDAndNetworkForUpdate :one
SELECT * FROM serverhosts
WHERE id = $1 AND mc_network_id = $2
FOR UPDATE;

-- name: GetServerhostsByNetworkID :many
SELECT * FROM serverhosts WHERE mc_network_id = $1;

-- name: UpdateServerhostLastKeepAlive :one
UPDATE serverhosts
SET last_keep_alive = NOW(), updated_at = NOW()
WHERE id = $1
    RETURNING *;

-- name: UpdateServerhostLastKeepAliveByNetwork :one
UPDATE serverhosts
SET last_keep_alive = NOW(), updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: GetServerHostsForNetworks :many
SELECT * FROM serverhosts
WHERE mc_network_id = ANY($1::UUID[])
ORDER BY mc_network_id, host_name;

-- name: GetServerHostsForNetwork :many
SELECT * FROM serverhosts
WHERE mc_network_id = $1
ORDER BY host_name;

-- name: GetServerHostsStatusForNetworks :many
SELECT id, mc_network_id, last_keep_alive, created_at
FROM serverhosts
WHERE mc_network_id = ANY($1::UUID[]);

-- name: DeleteServerhost :exec
DELETE FROM serverhosts WHERE id = $1;

-- name: DeleteServerhostByNetwork :exec
DELETE FROM serverhosts WHERE id = $1 AND mc_network_id = $2;

-- name: UpdateServerhostKeepAlive :one
UPDATE serverhosts
SET
    last_keep_alive = NOW(),
    started_at = $2,
    version = NULLIF(sqlc.arg(version)::text, ''),
    installed_java_versions = sqlc.arg(installed_java_versions)::INTEGER[],
    total_memory_bytes = CASE
        WHEN sqlc.arg(resource_specs_reported)::boolean THEN sqlc.narg(total_memory_bytes)::BIGINT
        ELSE total_memory_bytes
    END,
    total_disk_space_bytes = CASE
        WHEN sqlc.arg(resource_specs_reported)::boolean THEN sqlc.narg(total_disk_space_bytes)::BIGINT
        ELSE total_disk_space_bytes
    END,
    available_disk_space_bytes = CASE
        WHEN sqlc.arg(resource_specs_reported)::boolean THEN sqlc.narg(available_disk_space_bytes)::BIGINT
        ELSE available_disk_space_bytes
    END,
    operating_system = CASE
        WHEN sqlc.arg(resource_specs_reported)::boolean THEN sqlc.narg(operating_system)::TEXT
        ELSE operating_system
    END,
    operating_system_version = CASE
        WHEN sqlc.arg(resource_specs_reported)::boolean THEN sqlc.narg(operating_system_version)::TEXT
        ELSE operating_system_version
    END,
    architecture = CASE
        WHEN sqlc.arg(resource_specs_reported)::boolean THEN sqlc.narg(architecture)::TEXT
        ELSE architecture
    END,
    -- Auto-reactivate if started_at > deactivated_at
    deactivated_at = CASE
        WHEN deactivated_at IS NOT NULL AND $2 > deactivated_at THEN NULL
        ELSE deactivated_at
    END,
    updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: UpdateServerhostKeepAliveByNetwork :one
UPDATE serverhosts
SET
    last_keep_alive = NOW(),
    started_at = $3,
    version = NULLIF(sqlc.arg(version)::text, ''),
    installed_java_versions = sqlc.arg(installed_java_versions)::INTEGER[],
    total_memory_bytes = CASE
        WHEN sqlc.arg(resource_specs_reported)::boolean THEN sqlc.narg(total_memory_bytes)::BIGINT
        ELSE total_memory_bytes
    END,
    total_disk_space_bytes = CASE
        WHEN sqlc.arg(resource_specs_reported)::boolean THEN sqlc.narg(total_disk_space_bytes)::BIGINT
        ELSE total_disk_space_bytes
    END,
    available_disk_space_bytes = CASE
        WHEN sqlc.arg(resource_specs_reported)::boolean THEN sqlc.narg(available_disk_space_bytes)::BIGINT
        ELSE available_disk_space_bytes
    END,
    operating_system = CASE
        WHEN sqlc.arg(resource_specs_reported)::boolean THEN sqlc.narg(operating_system)::TEXT
        ELSE operating_system
    END,
    operating_system_version = CASE
        WHEN sqlc.arg(resource_specs_reported)::boolean THEN sqlc.narg(operating_system_version)::TEXT
        ELSE operating_system_version
    END,
    architecture = CASE
        WHEN sqlc.arg(resource_specs_reported)::boolean THEN sqlc.narg(architecture)::TEXT
        ELSE architecture
    END,
    -- Auto-reactivate if started_at > deactivated_at
    deactivated_at = CASE
        WHEN deactivated_at IS NOT NULL AND $3 > deactivated_at THEN NULL
        ELSE deactivated_at
    END,
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: DeactivateServerhost :one
UPDATE serverhosts
SET
    deactivated_at = NOW(),
    updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: DeactivateServerhostByNetwork :one
UPDATE serverhosts
SET
    deactivated_at = NOW(),
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: ReactivateServerhost :one
UPDATE serverhosts
SET
    deactivated_at = NULL,
    updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: ReactivateServerhostByNetwork :one
UPDATE serverhosts
SET
    deactivated_at = NULL,
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: GetActiveServerhostsForNetwork :many
SELECT * FROM serverhosts
WHERE mc_network_id = $1
  AND deactivated_at IS NULL
ORDER BY host_name;

-- name: IsServerhostActive :one
SELECT
    id,
    deactivated_at IS NULL as is_active,
    last_keep_alive,
    started_at
FROM serverhosts
WHERE id = $1;

-- name: IsServerhostActiveByNetwork :one
SELECT
    id,
    deactivated_at IS NULL as is_active,
    last_keep_alive,
    started_at
FROM serverhosts
WHERE id = $1
  AND mc_network_id = $2;

-- name: UpdateServerhost :one
UPDATE serverhosts
SET
    host_name = $2,
    maximum_memory = $3,
    serverhost_access_mode = $4,
    serverhost_custom_url = NULLIF(sqlc.arg(serverhost_custom_url)::text, ''),
    updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: UpdateServerhostByNetwork :one
UPDATE serverhosts
SET
    host_name = $3,
    maximum_memory = $4,
    serverhost_access_mode = $5,
    serverhost_custom_url = NULLIF(sqlc.arg(serverhost_custom_url)::text, ''),
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: SyncServerhostTargetedVersion :execrows
UPDATE serverhosts
SET
    targeted_version = $1,
    updated_at = NOW()
WHERE auto_update_targeted_version = TRUE
  AND targeted_version IS DISTINCT FROM $1;

-- name: GetServerhostUsageCount :one
SELECT COUNT(*) as usage_count
FROM servers
WHERE serverhost_id = $1
  AND state NOT IN ('STOPPED');

-- name: GetServerhostUsageCountByNetwork :one
SELECT COUNT(*) as usage_count
FROM servers
WHERE serverhost_id = $1
  AND mc_network_id = $2
  AND state NOT IN ('STOPPED');

-- name: GetServerhostByGatewaySlug :one
SELECT * FROM serverhosts
WHERE mc_network_id = $1
  AND serverhost_gateway_slug = $2;

-- name: UpdateServerhostGatewayLastConnectedByNetwork :one
UPDATE serverhosts
SET serverhost_gateway_last_connected_at = NOW(), updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;
