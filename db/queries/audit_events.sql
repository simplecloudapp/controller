-- name: InsertAuditEvent :exec
INSERT INTO audit_events (
    id,
    network_id,
    occurred_at,
    actor_type,
    actor_id,
    actor_name,
    action,
    resource_type,
    resource_id,
    resource_name,
    changes,
    request_id,
    client_ip
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13
);

-- name: InsertAuditEvents :exec
-- Records several events of one request in one statement. The values every
-- event of a request shares are scalars; the rest are parallel arrays. An
-- empty resource name or changes value is stored as NULL.
INSERT INTO audit_events (
    id,
    network_id,
    occurred_at,
    actor_type,
    actor_id,
    actor_name,
    action,
    resource_type,
    resource_id,
    resource_name,
    changes,
    request_id,
    client_ip
)
SELECT
    event.id,
    sqlc.arg(network_id)::UUID,
    sqlc.arg(occurred_at)::TIMESTAMPTZ,
    sqlc.arg(actor_type)::TEXT,
    sqlc.arg(actor_id)::TEXT,
    sqlc.narg(actor_name)::TEXT,
    event.action,
    event.resource_type,
    event.resource_id,
    NULLIF(event.resource_name, ''),
    NULLIF(event.changes, '')::JSONB,
    sqlc.arg(request_id)::TEXT,
    sqlc.narg(client_ip)::INET
-- Unnesting equally long arrays side by side pairs their elements.
FROM (
    SELECT
        unnest(sqlc.arg(ids)::UUID[]) AS id,
        unnest(sqlc.arg(actions)::TEXT[]) AS action,
        unnest(sqlc.arg(resource_types)::TEXT[]) AS resource_type,
        unnest(sqlc.arg(resource_ids)::TEXT[]) AS resource_id,
        unnest(sqlc.arg(resource_names)::TEXT[]) AS resource_name,
        unnest(sqlc.arg(changes)::TEXT[]) AS changes
) AS event;

-- name: ListAuditEvents :many
-- Newest first. Later pages pass the previous page's last (occurred_at, id) as
-- the cursor. Absent cursor and time bounds become infinite sentinels rather
-- than "IS NULL OR" so they remain index conditions under generic plans.
-- occurred_from is inclusive; occurred_to is exclusive.
SELECT *
FROM audit_events
WHERE network_id = sqlc.arg(network_id)
  AND (occurred_at, id) < (
      COALESCE(sqlc.narg(cursor_occurred_at)::TIMESTAMPTZ, 'infinity'::TIMESTAMPTZ),
      COALESCE(sqlc.narg(cursor_id)::UUID, 'ffffffff-ffff-ffff-ffff-ffffffffffff'::UUID)
  )
  AND occurred_at >= COALESCE(sqlc.narg(occurred_from)::TIMESTAMPTZ, '-infinity'::TIMESTAMPTZ)
  AND occurred_at < COALESCE(sqlc.narg(occurred_to)::TIMESTAMPTZ, 'infinity'::TIMESTAMPTZ)
  AND (sqlc.narg(action)::TEXT IS NULL OR action = sqlc.narg(action)::TEXT)
  AND (sqlc.narg(resource_type)::TEXT IS NULL OR resource_type = sqlc.narg(resource_type)::TEXT)
  AND (sqlc.narg(resource_id)::TEXT IS NULL OR resource_id = sqlc.narg(resource_id)::TEXT)
  AND (sqlc.narg(actor_id)::TEXT IS NULL OR actor_id = sqlc.narg(actor_id)::TEXT)
ORDER BY occurred_at DESC, id DESC
LIMIT sqlc.arg(page_limit)::INT;

-- name: DeleteAuditEventsOlderThan :execrows
-- Deletes at most batch_size of the oldest events strictly older than cutoff,
-- across all networks. Retention repeats it until a batch comes back short.
DELETE FROM audit_events
WHERE id IN (
    SELECT id
    FROM audit_events
    WHERE occurred_at < sqlc.arg(cutoff)::TIMESTAMPTZ
    ORDER BY occurred_at
    LIMIT sqlc.arg(batch_size)::INT
);
