-- name: GetPluginsForNetworks :many
SELECT * FROM plugins WHERE mc_network_id = ANY($1::UUID[]) ORDER BY name, id;

-- name: GetPluginByID :one
SELECT * FROM plugins WHERE id = $1;

-- name: GetPluginByIDAndNetwork :one
SELECT * FROM plugins WHERE id = $1 AND mc_network_id = $2;

-- name: GetPluginByIDAndNetworkForUpdate :one
SELECT * FROM plugins WHERE id = $1 AND mc_network_id = $2
FOR UPDATE;

-- name: GetPluginByDetails :one
SELECT * FROM plugins
WHERE mc_network_id = $1
  AND name = $2
  AND source_type = $3
  AND source_value = $4;

-- name: CreatePlugin :one
INSERT INTO plugins (mc_network_id, name, source_type, source_value)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: UpdatePlugin :one
UPDATE plugins
SET name = $2, source_type = $3, source_value = $4, updated_at = now()
WHERE id = $1
RETURNING *;

-- name: UpdatePluginByNetwork :one
UPDATE plugins
SET name = $3, source_type = $4, source_value = $5, updated_at = now()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: DeletePlugin :exec
DELETE FROM plugins WHERE id = $1;

-- name: DeletePluginByNetwork :exec
DELETE FROM plugins WHERE id = $1 AND mc_network_id = $2;

-- name: ListPluginsForNetwork :many
SELECT * FROM plugins WHERE mc_network_id = $1 ORDER BY name, id;
