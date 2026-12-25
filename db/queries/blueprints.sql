-- name: CreateBlueprint :one
INSERT INTO blueprints (
    mc_network_id,
    name,
    configurator,
    minecraft_version,
    server_url,
    server_software,
    software_version,
    runtime_config,
    workflow_steps
) VALUES (
             $1, $2, $3, $4, $5, $6, $7, $8, $9
         ) RETURNING *;

-- name: GetBlueprint :one
SELECT * FROM blueprints
WHERE id = $1;

-- name: GetBlueprintByIDAndNetwork :one
SELECT * FROM blueprints
WHERE id = $1
  AND mc_network_id = $2;

-- name: GetBlueprintByIDAndNetworkForUpdate :one
SELECT * FROM blueprints
WHERE id = $1
  AND mc_network_id = $2
FOR UPDATE;

-- name: ListBlueprintsByNetwork :many
SELECT * FROM blueprints
WHERE mc_network_id = $1
ORDER BY created_at DESC;

-- name: UpdateBlueprint :one
UPDATE blueprints
SET
    name = $2,
    configurator = $3,
    minecraft_version = $4,
    server_url = $5,
    server_software = $6,
    software_version = $7,
    runtime_config = $8,
    workflow_steps = $9,
    updated_at = NOW()
WHERE id = $1
    RETURNING *;

-- name: UpdateBlueprintByNetwork :one
UPDATE blueprints
SET
    name = $3,
    configurator = $4,
    minecraft_version = $5,
    server_url = $6,
    server_software = $7,
    software_version = $8,
    runtime_config = $9,
    workflow_steps = $10,
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: PatchBlueprint :one
UPDATE blueprints
SET
    name = COALESCE($2, name),
    configurator = COALESCE($3, configurator),
    minecraft_version = COALESCE($4, minecraft_version),
    server_url = COALESCE($5, server_url),
    server_software = COALESCE($6, server_software),
    software_version = COALESCE($7, software_version),
    runtime_config = COALESCE($8, runtime_config),
    workflow_steps = COALESCE($9, workflow_steps),
    updated_at = NOW()
WHERE id = $1
    RETURNING *;

-- name: PatchBlueprintByNetwork :one
UPDATE blueprints
SET
    name = COALESCE($3, name),
    configurator = COALESCE($4, configurator),
    minecraft_version = COALESCE($5, minecraft_version),
    server_url = COALESCE($6, server_url),
    server_software = COALESCE($7, server_software),
    software_version = COALESCE($8, software_version),
    runtime_config = COALESCE($9, runtime_config),
    workflow_steps = COALESCE($10, workflow_steps),
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: DeleteBlueprint :exec
DELETE FROM blueprints
WHERE id = $1;

-- name: DeleteBlueprintByNetwork :exec
DELETE FROM blueprints
WHERE id = $1
  AND mc_network_id = $2;

-- name: GetBlueprintTotalUsage :one
SELECT
    COALESCE(sg.count, 0) + COALESCE(ps.count, 0) as total_usage
FROM (
         SELECT COUNT(*) as count FROM server_groups WHERE server_groups.blueprint_id = $1
     ) sg
         CROSS JOIN (
    SELECT COUNT(*) as count FROM persistent_servers WHERE persistent_servers.blueprint_id = $1
) ps;

-- name: GetBlueprintTotalUsageByNetwork :one
SELECT
    COALESCE(sg.count, 0) + COALESCE(ps.count, 0) as total_usage
FROM (
         SELECT COUNT(*) as count
         FROM server_groups
         WHERE server_groups.blueprint_id = $1
           AND server_groups.mc_network_id = $2
     ) sg
         CROSS JOIN (
    SELECT COUNT(*) as count
    FROM persistent_servers
    WHERE persistent_servers.blueprint_id = $1
      AND persistent_servers.mc_network_id = $2
) ps;

-- name: GetBlueprintsForNetwork :many
SELECT * FROM blueprints
WHERE mc_network_id = $1
ORDER BY name;

-- name: GetBlueprintsForNetworks :many
SELECT * FROM blueprints
WHERE mc_network_id = ANY($1::UUID[])
ORDER BY mc_network_id, name;
