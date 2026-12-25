-- name: GetServersForNetwork :many
SELECT * FROM servers
WHERE mc_network_id = $1
ORDER BY server_group_id, numerical_id;

-- name: GetServersForNetworks :many
SELECT * FROM servers
WHERE mc_network_id = ANY($1::UUID[])
ORDER BY mc_network_id, server_group_id, numerical_id;

-- name: GetServersForServerGroup :many
SELECT * FROM servers
WHERE server_group_id = $1
ORDER BY numerical_id;

-- name: GetServersForServerGroups :many
SELECT * FROM servers
WHERE server_group_id = ANY($1::UUID[])
ORDER BY server_group_id, numerical_id;

-- name: GetServersForNetworkAndState :many
SELECT * FROM servers
WHERE mc_network_id = $1
  AND state = $2
ORDER BY server_group_id, numerical_id;

-- name: GetServersForNetworksAndState :many
SELECT * FROM servers
WHERE mc_network_id = ANY($1::UUID[])
  AND state = $2
ORDER BY mc_network_id, server_group_id, numerical_id;

-- name: GetServerByUniqueId :one
SELECT * FROM servers
WHERE id = $1
    LIMIT 1;

-- name: GetServerByUniqueIdAndNetwork :one
SELECT * FROM servers
WHERE id = $1
  AND mc_network_id = $2
LIMIT 1;

-- name: GetServerByUniqueIdAndNetworkForUpdate :one
SELECT * FROM servers
WHERE id = $1
  AND mc_network_id = $2
FOR UPDATE;

-- name: GetServerStatusSnapshotByIDAndNetwork :one
SELECT
    id,
    mc_network_id,
    server_group_id,
    persistent_server_id,
    serverhost_id,
    numerical_id,
    state
FROM servers
WHERE id = $1
  AND mc_network_id = $2
LIMIT 1;

-- name: GetServerWithDetails :one
SELECT 
    s.id,
    s.mc_network_id,
    s.server_group_id,
    s.persistent_server_id,
    s.serverhost_id,
    s.numerical_id,
    s.ip,
    s.port,
    s.min_memory,
    s.max_memory,
    s.max_players,
    s.properties,
    s.state,
    s.created_at,
    s.updated_at,
    sg.id as server_group_id_full,
    sg.name as server_group_name,
    sg.type as server_group_type,
    sg.tags as server_group_tags,
    sg.properties as server_group_properties,
    sg.deployment_strategy as server_group_deployment_strategy,
    sg.deployment_config as server_group_deployment_config,
    sg.scaling_config as server_group_scaling_config,
    sg.workflows_config as server_group_workflows_config,
    sg.source_type as server_group_source_type,
    sg.blueprint_id as server_group_blueprint_id,
    sg.image as server_group_image,
    sg.created_at as server_group_created_at,
    sg.updated_at as server_group_updated_at,
    b.id as blueprint_id_full,
    b.name as blueprint_name,
    b.configurator as blueprint_configurator,
    b.minecraft_version as blueprint_minecraft_version,
    b.server_url as blueprint_server_url,
    b.server_software as blueprint_server_software,
    b.software_version as blueprint_software_version,
    b.runtime_config as blueprint_runtime_config,
    b.workflow_steps as blueprint_workflow_steps,
    b.created_at as blueprint_created_at,
    b.updated_at as blueprint_updated_at,
    ps.id as persistent_server_id_full,
    ps.name as persistent_server_name,
    ps.type as persistent_server_type,
    ps.min_memory as persistent_server_min_memory,
    ps.max_memory as persistent_server_max_memory,
    ps.max_players as persistent_server_max_players,
    ps.tags as persistent_server_tags,
    ps.properties as persistent_server_properties,
    ps.serverhost_id as persistent_server_serverhost_id,
    ps.workflows_config as persistent_server_workflows_config,
    ps.source_type as persistent_server_source_type,
    ps.blueprint_id as persistent_server_blueprint_id,
    ps.image as persistent_server_image,
    ps.active as persistent_server_active,
    ps.created_at as persistent_server_created_at,
    ps.updated_at as persistent_server_updated_at,
    pb.id as ps_blueprint_id_full,
    pb.name as ps_blueprint_name,
    pb.configurator as ps_blueprint_configurator,
    pb.minecraft_version as ps_blueprint_minecraft_version,
    pb.server_url as ps_blueprint_server_url,
    pb.server_software as ps_blueprint_server_software,
    pb.software_version as ps_blueprint_software_version,
    pb.runtime_config as ps_blueprint_runtime_config,
    pb.workflow_steps as ps_blueprint_workflow_steps,
    pb.created_at as ps_blueprint_created_at,
    pb.updated_at as ps_blueprint_updated_at
FROM servers s
LEFT JOIN server_groups sg ON s.server_group_id = sg.id
LEFT JOIN blueprints b ON sg.blueprint_id = b.id
LEFT JOIN persistent_servers ps ON s.persistent_server_id = ps.id
LEFT JOIN blueprints pb ON ps.blueprint_id = pb.id
WHERE s.id = $1;

-- name: GetServerWithDetailsByNetwork :one
SELECT
    s.id,
    s.mc_network_id,
    s.server_group_id,
    s.persistent_server_id,
    s.serverhost_id,
    s.numerical_id,
    s.ip,
    s.port,
    s.min_memory,
    s.max_memory,
    s.max_players,
    s.properties,
    s.state,
    s.created_at,
    s.updated_at,
    sg.id as server_group_id_full,
    sg.name as server_group_name,
    sg.type as server_group_type,
    sg.tags as server_group_tags,
    sg.properties as server_group_properties,
    sg.deployment_strategy as server_group_deployment_strategy,
    sg.deployment_config as server_group_deployment_config,
    sg.scaling_config as server_group_scaling_config,
    sg.workflows_config as server_group_workflows_config,
    sg.source_type as server_group_source_type,
    sg.blueprint_id as server_group_blueprint_id,
    sg.image as server_group_image,
    sg.created_at as server_group_created_at,
    sg.updated_at as server_group_updated_at,
    b.id as blueprint_id_full,
    b.name as blueprint_name,
    b.configurator as blueprint_configurator,
    b.minecraft_version as blueprint_minecraft_version,
    b.server_url as blueprint_server_url,
    b.server_software as blueprint_server_software,
    b.software_version as blueprint_software_version,
    b.runtime_config as blueprint_runtime_config,
    b.workflow_steps as blueprint_workflow_steps,
    b.created_at as blueprint_created_at,
    b.updated_at as blueprint_updated_at,
    ps.id as persistent_server_id_full,
    ps.name as persistent_server_name,
    ps.type as persistent_server_type,
    ps.min_memory as persistent_server_min_memory,
    ps.max_memory as persistent_server_max_memory,
    ps.max_players as persistent_server_max_players,
    ps.tags as persistent_server_tags,
    ps.properties as persistent_server_properties,
    ps.serverhost_id as persistent_server_serverhost_id,
    ps.workflows_config as persistent_server_workflows_config,
    ps.source_type as persistent_server_source_type,
    ps.blueprint_id as persistent_server_blueprint_id,
    ps.image as persistent_server_image,
    ps.active as persistent_server_active,
    ps.created_at as persistent_server_created_at,
    ps.updated_at as persistent_server_updated_at,
    pb.id as ps_blueprint_id_full,
    pb.name as ps_blueprint_name,
    pb.configurator as ps_blueprint_configurator,
    pb.minecraft_version as ps_blueprint_minecraft_version,
    pb.server_url as ps_blueprint_server_url,
    pb.server_software as ps_blueprint_server_software,
    pb.software_version as ps_blueprint_software_version,
    pb.runtime_config as ps_blueprint_runtime_config,
    pb.workflow_steps as ps_blueprint_workflow_steps,
    pb.created_at as ps_blueprint_created_at,
    pb.updated_at as ps_blueprint_updated_at
FROM servers s
LEFT JOIN server_groups sg ON s.server_group_id = sg.id
LEFT JOIN blueprints b ON sg.blueprint_id = b.id
LEFT JOIN persistent_servers ps ON s.persistent_server_id = ps.id
LEFT JOIN blueprints pb ON ps.blueprint_id = pb.id
WHERE s.id = $1
  AND s.mc_network_id = $2;

-- name: GetActiveServersForNetwork :many
SELECT * FROM servers
WHERE mc_network_id = $1
  AND state NOT IN ('STOPPED')
ORDER BY server_group_id, numerical_id;

-- name: CreateServer :one
INSERT INTO servers (
    mc_network_id,
    server_group_id,
    persistent_server_id,
    serverhost_id,
    numerical_id,
    min_memory,
    max_memory,
    max_players,
    properties,
    state
) VALUES (
             $1, $2, $3, $4, $5, $6, $7, $8, $9, $10
) RETURNING *;

-- name: DeleteServer :exec
DELETE FROM servers
WHERE id = $1;

-- name: DeleteServerByNetwork :exec
DELETE FROM servers
WHERE id = $1
  AND mc_network_id = $2;

-- name: DeleteServerUnchangedSinceByNetwork :execrows
DELETE FROM servers
WHERE id = $1
  AND mc_network_id = $2
  AND state = $3
  AND updated_at = $4;

-- name: UpdateServerIpAndPort :exec
UPDATE servers
SET ip = $2,
    port = $3,
    last_activity = NOW(),
    updated_at = NOW()
WHERE id = $1;

-- name: UpdateServerState :exec
UPDATE servers
SET state = $2,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdateServerStateByNetwork :exec
UPDATE servers
SET state = $3,
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2;

-- name: TransitionServerQueuedToPreparingByNetwork :execrows
UPDATE servers
SET state = 'PREPARING',
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
  AND state = 'QUEUED';

-- name: TransitionServerStartingToAvailableByNetwork :execrows
UPDATE servers
SET state = 'AVAILABLE',
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
  AND state = 'STARTING';

-- name: TransitionServerToStoppingByNetwork :execrows
UPDATE servers
SET state = 'STOPPING',
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
  AND state NOT IN ('STOPPING', 'CLEANUP', 'STOPPED');

-- name: UpdateServerToStarting :exec
UPDATE servers
SET state = 'STARTING',
    ip = $2,
    port = $3,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdateServerToStartingByNetwork :one
UPDATE servers
SET state = 'STARTING',
    ip = $3,
    port = $4,
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2
  AND state IN ('QUEUED', 'PREPARING', 'STARTING')
RETURNING *;

-- name: UpdateServerProperties :exec
UPDATE servers
SET properties = $2,
    updated_at = NOW()
WHERE id = $1;

-- name: UpdateServerPropertiesByNetwork :exec
UPDATE servers
SET properties = $3,
    updated_at = NOW()
WHERE id = $1
  AND mc_network_id = $2;

-- name: UpdateServerCloudAPIVersionByNetwork :exec
-- Leaves updated_at alone, because no client reads the version. Skips an unchanged
-- version, because every update of a server counts as a change to its network.
UPDATE servers
SET cloud_api_version = sqlc.arg(cloud_api_version)::text
WHERE id = $1
  AND mc_network_id = $2
  AND cloud_api_version IS DISTINCT FROM sqlc.arg(cloud_api_version)::text;

-- name: PatchServer :one
UPDATE servers
SET
    min_memory = COALESCE($2, min_memory),
    max_memory = COALESCE($3, max_memory),
    max_players = COALESCE($4, max_players),
    properties = COALESCE($5, properties),
    state = COALESCE($6, state),
    updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: PatchServerByNetwork :one
UPDATE servers
SET
    min_memory = COALESCE($3, min_memory),
    max_memory = COALESCE($4, max_memory),
    max_players = COALESCE($5, max_players),
    properties = COALESCE($6, properties),
    state = COALESCE($7, state),
    updated_at = sqlc.arg(updated_at)
WHERE id = $1
  AND mc_network_id = $2
RETURNING *;

-- name: ListServersByServerGroup :many
SELECT * FROM servers
WHERE mc_network_id = $1
  AND server_group_id = $2
ORDER BY numerical_id;

-- name: GetServersForServerGroupByNetwork :many
SELECT * FROM servers
WHERE mc_network_id = $1
  AND server_group_id = $2
ORDER BY numerical_id;

-- name: GetServerByGroupAndNumericalIDByNetwork :one
SELECT * FROM servers
WHERE mc_network_id = $1
  AND server_group_id = $2
  AND numerical_id = $3
LIMIT 1;

-- name: GetServerForPersistentServerByNetwork :one
SELECT * FROM servers
WHERE mc_network_id = $1
  AND persistent_server_id = $2
LIMIT 1;

-- name: ListServersByNetwork :many
SELECT * FROM servers
WHERE mc_network_id = $1
ORDER BY server_group_id, numerical_id;

-- name: ListServersWithFilters :many
SELECT 
    s.id,
    s.mc_network_id,
    s.server_group_id,
    s.persistent_server_id,
    s.serverhost_id,
    s.numerical_id,
    s.ip,
    s.port,
    s.min_memory,
    s.max_memory,
    s.max_players,
    s.properties,
    s.state,
    s.created_at,
    s.updated_at,
    sg.id as server_group_id_full,
    sg.name as server_group_name,
    sg.type as server_group_type,
    sg.tags as server_group_tags,
    sg.properties as server_group_properties,
    sg.deployment_strategy as server_group_deployment_strategy,
    sg.deployment_config as server_group_deployment_config,
    sg.scaling_config as server_group_scaling_config,
    sg.workflows_config as server_group_workflows_config,
    sg.source_type as server_group_source_type,
    sg.blueprint_id as server_group_blueprint_id,
    sg.image as server_group_image,
    sg.created_at as server_group_created_at,
    sg.updated_at as server_group_updated_at,
    b.id as blueprint_id_full,
    b.name as blueprint_name,
    b.configurator as blueprint_configurator,
    b.minecraft_version as blueprint_minecraft_version,
    b.server_url as blueprint_server_url,
    b.server_software as blueprint_server_software,
    b.software_version as blueprint_software_version,
    b.runtime_config as blueprint_runtime_config,
    b.workflow_steps as blueprint_workflow_steps,
    b.created_at as blueprint_created_at,
    b.updated_at as blueprint_updated_at,
    ps.id as persistent_server_id_full,
    ps.name as persistent_server_name,
    ps.type as persistent_server_type,
    ps.min_memory as persistent_server_min_memory,
    ps.max_memory as persistent_server_max_memory,
    ps.max_players as persistent_server_max_players,
    ps.tags as persistent_server_tags,
    ps.properties as persistent_server_properties,
    ps.serverhost_id as persistent_server_serverhost_id,
    ps.workflows_config as persistent_server_workflows_config,
    ps.source_type as persistent_server_source_type,
    ps.blueprint_id as persistent_server_blueprint_id,
    ps.image as persistent_server_image,
    ps.active as persistent_server_active,
    ps.created_at as persistent_server_created_at,
    ps.updated_at as persistent_server_updated_at,
    pb.id as ps_blueprint_id_full,
    pb.name as ps_blueprint_name,
    pb.configurator as ps_blueprint_configurator,
    pb.minecraft_version as ps_blueprint_minecraft_version,
    pb.server_url as ps_blueprint_server_url,
    pb.server_software as ps_blueprint_server_software,
    pb.software_version as ps_blueprint_software_version,
    pb.runtime_config as ps_blueprint_runtime_config,
    pb.workflow_steps as ps_blueprint_workflow_steps,
    pb.created_at as ps_blueprint_created_at,
    pb.updated_at as ps_blueprint_updated_at
FROM servers s
LEFT JOIN server_groups sg ON s.server_group_id = sg.id
LEFT JOIN blueprints b ON sg.blueprint_id = b.id
LEFT JOIN persistent_servers ps ON s.persistent_server_id = ps.id
LEFT JOIN blueprints pb ON ps.blueprint_id = pb.id
WHERE s.mc_network_id = $1
  AND (COALESCE(cardinality(sqlc.arg(server_ids)::UUID[]), 0) = 0 OR s.id = ANY(sqlc.arg(server_ids)::UUID[]))
  AND (COALESCE(cardinality(sqlc.arg(server_group_ids)::UUID[]), 0) = 0 OR s.server_group_id = ANY(sqlc.arg(server_group_ids)::UUID[]))
  AND (COALESCE(cardinality(sqlc.arg(states)::TEXT[]), 0) = 0 OR s.state = ANY(sqlc.arg(states)::TEXT[]))
  AND (COALESCE(cardinality(sqlc.arg(serverhost_ids)::UUID[]), 0) = 0 OR s.serverhost_id = ANY(sqlc.arg(serverhost_ids)::UUID[]))
  AND (COALESCE(cardinality(sqlc.arg(persistent_server_ids)::UUID[]), 0) = 0 OR s.persistent_server_id = ANY(sqlc.arg(persistent_server_ids)::UUID[]))
  AND (COALESCE(cardinality(sqlc.arg(types)::TEXT[]), 0) = 0 OR sg.type = ANY(sqlc.arg(types)::TEXT[]) OR ps.type = ANY(sqlc.arg(types)::TEXT[]))
  AND (COALESCE(cardinality(sqlc.arg(tags)::TEXT[]), 0) = 0 OR sg.tags && sqlc.arg(tags)::TEXT[] OR ps.tags && sqlc.arg(tags)::TEXT[])
  AND (COALESCE(cardinality(sqlc.arg(names)::TEXT[]), 0) = 0 OR sg.name = ANY(sqlc.arg(names)::TEXT[]) OR ps.name = ANY(sqlc.arg(names)::TEXT[]))
  AND (COALESCE(cardinality(sqlc.arg(numerical_ids)::INT[]), 0) = 0 OR s.numerical_id = ANY(sqlc.arg(numerical_ids)::INT[]))
  AND (
      sqlc.arg(allow_all)::BOOL
      OR s.id = ANY(sqlc.arg(allowed_server_ids)::UUID[])
      OR (sqlc.arg(group_wildcard)::BOOL AND s.server_group_id IS NOT NULL)
      OR s.server_group_id = ANY(sqlc.arg(allowed_group_ids)::UUID[])
      OR (sqlc.arg(persistent_wildcard)::BOOL AND s.persistent_server_id IS NOT NULL)
      OR s.persistent_server_id = ANY(sqlc.arg(allowed_persistent_server_ids)::UUID[])
  )
ORDER BY
  CASE WHEN sqlc.arg(sort_by)::TEXT = 'created_at' AND sqlc.arg(sort_order)::TEXT = 'asc' THEN s.created_at END ASC,
  CASE WHEN sqlc.arg(sort_by)::TEXT = 'created_at' AND sqlc.arg(sort_order)::TEXT = 'desc' THEN s.created_at END DESC,
  CASE WHEN sqlc.arg(sort_by)::TEXT = 'updated_at' AND sqlc.arg(sort_order)::TEXT = 'asc' THEN s.updated_at END ASC,
  CASE WHEN sqlc.arg(sort_by)::TEXT = 'updated_at' AND sqlc.arg(sort_order)::TEXT = 'desc' THEN s.updated_at END DESC,
  CASE WHEN sqlc.arg(sort_by)::TEXT = 'numerical_id' AND sqlc.arg(sort_order)::TEXT = 'asc' THEN s.numerical_id END ASC,
  CASE WHEN sqlc.arg(sort_by)::TEXT = 'numerical_id' AND sqlc.arg(sort_order)::TEXT = 'desc' THEN s.numerical_id END DESC,
  CASE WHEN sqlc.arg(sort_by)::TEXT = 'state' AND sqlc.arg(sort_order)::TEXT = 'asc' THEN s.state END ASC,
  CASE WHEN sqlc.arg(sort_by)::TEXT = 'state' AND sqlc.arg(sort_order)::TEXT = 'desc' THEN s.state END DESC,
  s.server_group_id, s.numerical_id, s.id
LIMIT CASE WHEN sqlc.arg(limit_enabled)::BOOL THEN sqlc.arg(page_limit)::INT END
OFFSET sqlc.arg(page_offset)::INT;
