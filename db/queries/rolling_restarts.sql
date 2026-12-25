-- name: StartRollingRestart :exec
INSERT INTO rolling_restarts (mc_network_id, server_group_id, started_at)
VALUES ($1, $2, statement_timestamp())
ON CONFLICT (mc_network_id, server_group_id) DO UPDATE
SET id = EXCLUDED.id, started_at = EXCLUDED.started_at;

-- name: GetRollingRestart :one
SELECT * FROM rolling_restarts
WHERE mc_network_id = $1 AND server_group_id = $2;

-- name: GetRollingRestartsForNetworks :many
SELECT * FROM rolling_restarts
WHERE mc_network_id = ANY($1::uuid[])
ORDER BY mc_network_id, server_group_id;

-- name: DeleteRollingRestart :exec
DELETE FROM rolling_restarts
WHERE mc_network_id = $1 AND server_group_id = $2;

-- name: CompleteRollingRestart :execrows
-- Check authoritative server rows, including STOPPING servers, before completion.
-- The operation ID prevents a stale reconciliation from deleting a newer restart.
DELETE FROM rolling_restarts AS restart
WHERE restart.mc_network_id = $1 AND restart.server_group_id = $2 AND restart.id = $3
  AND NOT EXISTS (
    SELECT 1 FROM servers
    WHERE servers.mc_network_id = restart.mc_network_id
      AND servers.server_group_id = restart.server_group_id
      AND servers.created_at < restart.started_at
      AND servers.state NOT IN ('STOPPED', 'CLEANUP')
  );
