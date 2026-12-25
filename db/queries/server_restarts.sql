-- name: CompleteServerRestartRequests :many
-- Exclusions prevent automatic stops only. Old servers on excluded networks
-- and servers still stopping keep the request open.
UPDATE server_restart_requests AS request
SET completed_at = now()
WHERE request.cancelled_at IS NULL
  AND request.completed_at IS NULL
  AND NOT EXISTS (
    SELECT 1 FROM server_restart_instances AS instance
    WHERE instance.created_at < request.cutoff
  )
RETURNING request.id;

-- name: ListServerRestartCandidates :many
-- Any open request that covers the server's network and cutoff and has its
-- window open allows its stop.
SELECT instance.id, instance.mc_network_id
FROM server_restart_instances AS instance
WHERE instance.reachable
  AND instance.state IN ('AVAILABLE', 'INGAME')
  AND EXISTS (
      SELECT 1
      FROM server_restart_requests AS request
      WHERE request.cancelled_at IS NULL
        AND request.completed_at IS NULL
        AND instance.created_at < request.cutoff
        AND instance.mc_network_id <> ALL (request.excluded_network_ids)
        AND server_restart_window_contains(request.window_start, request.window_end, @now::timestamptz)
  )
ORDER BY instance.mc_network_id, instance.created_at, instance.id;

-- name: StopServerForRestartByNetwork :execrows
-- Lock the allowing request against cancellation for the duration of this update.
UPDATE servers AS target
SET state = 'STOPPING', updated_at = now()
WHERE target.id = @server_id
  AND target.mc_network_id = @mc_network_id
  AND target.state IN ('AVAILABLE', 'INGAME')
  AND EXISTS (
      SELECT 1
      FROM server_restart_requests AS request
      JOIN server_restart_instances AS instance ON instance.id = target.id
      WHERE request.cancelled_at IS NULL
        AND request.completed_at IS NULL
        AND target.created_at < request.cutoff
        AND target.mc_network_id <> ALL (request.excluded_network_ids)
        AND server_restart_window_contains(request.window_start, request.window_end, @now::timestamptz)
        AND instance.reachable
      FOR SHARE OF request
  );
