-- name: RegisterMCNetwork :one
INSERT INTO mc_networks (name, display_name)
VALUES (sqlc.arg(name), sqlc.narg(display_name))
    RETURNING *;

-- name: RenameMCNetwork :one
-- Sets a network's name and, unless the display name is NULL, its display name.
UPDATE mc_networks
SET
    name = sqlc.arg(name),
    display_name = COALESCE(sqlc.narg(display_name), display_name),
    updated_at = NOW()
WHERE id = sqlc.arg(id)
    RETURNING *;

-- name: GetMcNetworkById :one
SELECT * FROM mc_networks
WHERE id = $1
LIMIT 1;

-- name: GetMcNetworkByIdForUpdate :one
-- Locks the network against concurrent writes and against new rows that
-- reference it, as deleting it would.
SELECT * FROM mc_networks
WHERE id = $1
FOR UPDATE;

-- name: GetMcNetworkByIdForNoKeyUpdate :one
-- Locks the network against concurrent writes, as updating a non-key column
-- would, without blocking new rows that reference it.
SELECT * FROM mc_networks
WHERE id = $1
FOR NO KEY UPDATE;

-- name: GetUnassignedNetworksWithActiveHosts :many
SELECT DISTINCT n.*
FROM mc_networks n
         INNER JOIN serverhosts s ON n.id = s.mc_network_id
WHERE s.last_keep_alive > NOW() - INTERVAL '1 minute'
  AND n.assigned_controller_id IS NULL;

-- name: AssignControllerToNetwork :execrows
UPDATE mc_networks
SET
    assigned_controller_id = $2,
    updated_at = NOW()
WHERE id = $1
  AND assigned_controller_id IS NULL;

-- name: GetNetworksForController :many
SELECT * FROM mc_networks
WHERE assigned_controller_id = $1
ORDER BY created_at;

-- name: UnassignControllersFromInactiveNetworks :exec
UPDATE mc_networks
SET assigned_controller_id = NULL,
    updated_at = NOW()
WHERE assigned_controller_id IS NOT NULL
  AND NOT EXISTS (
    SELECT 1
    FROM serverhosts
    WHERE serverhosts.mc_network_id = mc_networks.id
      AND serverhosts.last_keep_alive > NOW() - INTERVAL '1 minute'
);

-- name: AddNetworkPassword :one
-- password_hash is NOT NULL, and every release so far, this one included,
-- reads it into a string, so a new password gets an empty value there.
-- Dropping the column takes two releases: one that stops reading and writing
-- it, then one that drops it.
INSERT INTO mc_network_passwords (mc_network_id, password_hash, password_sha256, name)
VALUES ($1, '', $2, $3)
    RETURNING *;

-- name: DeleteNetworkPassword :exec
DELETE FROM mc_network_passwords
WHERE id = $1;

-- name: DeleteNetworkPasswordByNetwork :exec
DELETE FROM mc_network_passwords
WHERE id = $1 AND mc_network_id = $2;

-- name: DeactivateNetworkPassword :exec
UPDATE mc_network_passwords
SET active = FALSE,
    updated_at = NOW()
WHERE id = $1;

-- name: GetActiveNetworkPasswords :many
SELECT * FROM mc_network_passwords
WHERE mc_network_id = $1
  AND active = TRUE
ORDER BY created_at;

-- name: GetAllNetworkPasswords :many
SELECT * FROM mc_network_passwords
WHERE mc_network_id = $1
ORDER BY created_at;

-- name: GetNetworkPasswordById :one
SELECT * FROM mc_network_passwords
WHERE id = $1
LIMIT 1;

-- name: GetNetworkPasswordByIdAndNetworkForUpdate :one
SELECT * FROM mc_network_passwords
WHERE id = $1 AND mc_network_id = $2
FOR UPDATE;

-- name: GetServerhostPasswordsByNetworkForUpdate :many
-- Locks a network's passwords (API keys) named for a serverhost the way the
-- CLI names the ones it creates for it: "serverhost-<serverhost ID>", or
-- "serverhost-<serverhost ID>-<suffix>" for a further one, such as when the
-- CLI sets up a serverhost that is already registered. The password table has
-- no serverhost column, so the name is the only link.
SELECT * FROM mc_network_passwords
WHERE mc_network_id = sqlc.arg(mc_network_id)
  AND (
    name = 'serverhost-' || sqlc.arg(serverhost_id)::uuid::text
    OR starts_with(name, 'serverhost-' || sqlc.arg(serverhost_id)::uuid::text || '-')
  )
ORDER BY created_at
FOR UPDATE;

-- name: GetNetworkPasswordName :one
-- Returns the current, possibly NULL, name of a network password (API key),
-- active or not. A key ID from another network does not resolve.
SELECT name
FROM mc_network_passwords
WHERE id = sqlc.arg(id)
  AND mc_network_id = sqlc.arg(mc_network_id);

-- name: DeleteMCNetworkChildren :exec
-- Deletes a network's rows whose foreign keys to it do not cascade, without
-- locking the network row.
WITH deleted_servers AS (
    DELETE FROM servers WHERE mc_network_id = sqlc.arg(network_id)::uuid
),
deleted_persistent_servers AS (
    DELETE FROM persistent_servers WHERE mc_network_id = sqlc.arg(network_id)::uuid
),
deleted_server_groups AS (
    DELETE FROM server_groups WHERE mc_network_id = sqlc.arg(network_id)::uuid
),
deleted_serverhosts AS (
    DELETE FROM serverhosts WHERE mc_network_id = sqlc.arg(network_id)::uuid
),
deleted_blueprints AS (
    DELETE FROM blueprints WHERE mc_network_id = sqlc.arg(network_id)::uuid
),
deleted_network_environment_variables AS (
    DELETE FROM network_environment_variables WHERE mc_network_id = sqlc.arg(network_id)::uuid
),
deleted_network_secrets AS (
    DELETE FROM network_secrets WHERE mc_network_id = sqlc.arg(network_id)::uuid
),
deleted_network_encryption_keys AS (
    DELETE FROM network_encryption_keys WHERE mc_network_id = sqlc.arg(network_id)::uuid
)
SELECT 1;

-- name: DeleteMCNetwork :exec
-- Deletes a network; its remaining rows cascade.
DELETE FROM mc_networks WHERE id = $1;

-- name: ListAllMCNetworks :many
SELECT * FROM mc_networks
ORDER BY created_at DESC;
