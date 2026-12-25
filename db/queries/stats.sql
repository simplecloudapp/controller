-- name: GetNetworkStats :one
WITH server_stats AS (
    SELECT 
        COUNT(*) as total_servers,
        COUNT(*) FILTER (WHERE state NOT IN ('STOPPED')) as active_servers,
        COALESCE(SUM(max_memory) FILTER (WHERE state NOT IN ('STOPPED')), 0) as total_memory_allocated,
        COALESCE(SUM(max_players) FILTER (WHERE state NOT IN ('STOPPED')), 0) as total_player_capacity,
        COUNT(*) FILTER (WHERE state = 'QUEUED') as servers_queued,
        COUNT(*) FILTER (WHERE state = 'PREPARING') as servers_preparing,
        COUNT(*) FILTER (WHERE state = 'STARTING') as servers_starting,
        COUNT(*) FILTER (WHERE state = 'AVAILABLE') as servers_available,
        COUNT(*) FILTER (WHERE state = 'INGAME') as servers_ingame,
        COUNT(*) FILTER (WHERE state = 'STOPPING') as servers_stopping,
        COUNT(*) FILTER (WHERE state = 'STOPPED') as servers_stopped
    FROM servers WHERE servers.mc_network_id = sqlc.arg(network_id)
),
group_stats AS (
    SELECT 
        COUNT(*) as total_groups,
        COUNT(*) FILTER (WHERE active = true) as active_groups
    FROM server_groups WHERE server_groups.mc_network_id = sqlc.arg(network_id)
),
persistent_stats AS (
    SELECT 
        COUNT(*) as total_persistent,
        COUNT(*) FILTER (WHERE active = true) as active_persistent
    FROM persistent_servers WHERE persistent_servers.mc_network_id = sqlc.arg(network_id)
),
host_stats AS (
    SELECT 
        COUNT(*) as total_hosts,
        COUNT(*) FILTER (WHERE deactivated_at IS NULL) as active_hosts,
        COALESCE(SUM(maximum_memory) FILTER (WHERE deactivated_at IS NULL), 0) as total_host_memory
    FROM serverhosts WHERE serverhosts.mc_network_id = sqlc.arg(network_id)
)
SELECT 
    s.total_servers,
    s.active_servers,
    s.total_memory_allocated,
    s.total_player_capacity,
    s.servers_queued,
    s.servers_preparing,
    s.servers_starting,
    s.servers_available,
    s.servers_ingame,
    s.servers_stopping,
    s.servers_stopped,
    g.total_groups,
    g.active_groups,
    p.total_persistent,
    p.active_persistent,
    h.total_hosts,
    h.active_hosts,
    h.total_host_memory
FROM server_stats s, group_stats g, persistent_stats p, host_stats h;

-- name: GetActiveServerIDs :many
SELECT id FROM servers
WHERE servers.mc_network_id = sqlc.arg(network_id)
  AND state NOT IN ('STOPPED')
ORDER BY id;

-- name: GetActiveNonProxyServerIDs :many
SELECT s.id FROM servers s
LEFT JOIN server_groups sg ON s.server_group_id = sg.id
LEFT JOIN persistent_servers ps ON s.persistent_server_id = ps.id
WHERE s.mc_network_id = sqlc.arg(network_id)
  AND s.state NOT IN ('STOPPED')
  AND (
    (sg.type IS NOT NULL AND sg.type != 'PROXY')
    OR (ps.type IS NOT NULL AND ps.type != 'PROXY')
  )
ORDER BY s.id;

-- name: ListActiveServersForPersistentServerPlayerCount :many
SELECT
    id,
    persistent_server_id
FROM servers
WHERE mc_network_id = sqlc.arg(network_id)
  AND state = ANY(sqlc.arg(states)::TEXT[])
  AND persistent_server_id = ANY(sqlc.arg(persistent_server_ids)::UUID[])
ORDER BY persistent_server_id, id;
