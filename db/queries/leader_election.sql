-- name: TryBecomeLeader :one
UPDATE leader_election
SET leader_id          = $1,
    lease_expires      = clock_timestamp() + INTERVAL '30 seconds',
    last_heartbeat     = clock_timestamp(),
    leader_transitions = CASE
                             WHEN leader_id != $1 THEN leader_transitions + 1
                             ELSE leader_transitions
        END
WHERE id = 1
  AND (lease_expires < clock_timestamp() OR leader_id = $1)
RETURNING *;

-- name: ExpireLeaseOfLeader :exec
UPDATE leader_election
SET lease_expires = clock_timestamp()
WHERE id = 1
  AND leader_id = $1;
