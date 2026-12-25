-- migrate:up

-- Append-only audit history. Actor, resource, and network columns are snapshots
-- without foreign keys so history survives deleting the user, key, resource, or
-- network. Retention removes old rows.
CREATE TABLE audit_events (
    id            UUID        PRIMARY KEY,
    network_id    UUID        NOT NULL,
    occurred_at   TIMESTAMPTZ NOT NULL,
    actor_type    TEXT        NOT NULL,
    actor_id      TEXT        NOT NULL,
    actor_name    TEXT,
    action        TEXT        NOT NULL,
    resource_type TEXT        NOT NULL,
    resource_id   TEXT        NOT NULL,
    resource_name TEXT,
    changes       JSONB,
    request_id    TEXT        NOT NULL DEFAULT '',
    client_ip     INET,
    CONSTRAINT audit_events_actor_type_check CHECK (actor_type IN ('user', 'api_key'))
);

-- Serves the per-network timeline, newest first, with (occurred_at, id) keyset paging.
CREATE INDEX idx_audit_events_network_occurred_at
    ON audit_events (network_id, occurred_at DESC, id DESC);

-- Serves the cluster-wide retention delete.
CREATE INDEX idx_audit_events_occurred_at
    ON audit_events (occurred_at);

-- migrate:down

DROP TABLE audit_events;
