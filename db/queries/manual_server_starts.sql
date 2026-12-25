-- name: CreateManualServerStart :one
INSERT INTO manual_server_starts (
    mc_network_id,
    server_group_id
) VALUES (
    $1, $2
) RETURNING *;

-- name: GetManualServerStartsForNetworks :many
SELECT *
FROM manual_server_starts
WHERE mc_network_id = ANY($1::UUID[])
ORDER BY mc_network_id, created_at, id;

-- name: DeleteManualServerStartsByIDs :exec
DELETE FROM manual_server_starts
WHERE id = ANY($1::UUID[]);

-- name: DeleteManualServerStartsForGroupByNetwork :exec
DELETE FROM manual_server_starts
WHERE mc_network_id = $1
  AND server_group_id = $2;

-- name: FailManualServerStartsByIDs :exec
UPDATE manual_server_starts
SET status = 'failed',
    failure_reason = $2
WHERE id = ANY($1::UUID[]);

-- name: CleanupFailedManualServerStarts :exec
DELETE FROM manual_server_starts
WHERE status = 'failed'
  AND created_at < $1;
