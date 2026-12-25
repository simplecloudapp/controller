-- name: GetAllControllers :many
SELECT id, created_at, updated_at
FROM controllers
ORDER BY created_at DESC;

-- name: GetControllerWithLeastNetworks :one
SELECT c.id,
       c.created_at,
       c.updated_at
FROM controllers c
         LEFT JOIN mc_networks mn ON c.id = mn.assigned_controller_id
WHERE c.updated_at > NOW() - INTERVAL '20 seconds'
GROUP BY c.id, c.created_at, c.updated_at
ORDER BY COUNT(mn.id) ASC, c.created_at ASC
LIMIT 1;

-- name: CreateOrUpdateController :one
INSERT INTO controllers (id, created_at, updated_at)
VALUES ($1, NOW(), NOW())
ON CONFLICT (id) DO UPDATE SET
    updated_at = NOW()
RETURNING *;

-- name: CleanupInactiveControllers :exec
WITH inactive_controller_ids AS (
    SELECT id
    FROM controllers
    WHERE updated_at < NOW() - INTERVAL '20 seconds'
    ),
    updated_networks AS (
UPDATE mc_networks
SET assigned_controller_id = NULL,
    updated_at = NOW()
WHERE assigned_controller_id IN (SELECT id FROM inactive_controller_ids)
    RETURNING 1
    )
DELETE FROM controllers
WHERE id IN (SELECT id FROM inactive_controller_ids);

-- name: LockController :exec
SELECT id FROM controllers
WHERE id = $1
FOR UPDATE;

-- name: UnassignControllerFromNetworks :exec
UPDATE mc_networks
SET assigned_controller_id = NULL,
    updated_at = NOW()
WHERE assigned_controller_id = sqlc.arg(controller_id)::text;

-- name: DeleteController :exec
DELETE FROM controllers
WHERE id = $1;
