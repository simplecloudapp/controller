-- migrate:up

CREATE TABLE IF NOT EXISTS manual_server_starts
(
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mc_network_id     UUID NOT NULL,
    server_group_id   UUID NOT NULL,
    status            TEXT NOT NULL DEFAULT 'pending',
    failure_reason    TEXT,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT fk_manual_server_starts_network
        FOREIGN KEY (mc_network_id) REFERENCES mc_networks (id) ON DELETE CASCADE,
    CONSTRAINT fk_manual_server_starts_group_network
        FOREIGN KEY (server_group_id, mc_network_id) REFERENCES server_groups (id, mc_network_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_manual_server_starts_network_group_created
    ON manual_server_starts (mc_network_id, server_group_id, created_at);

-- migrate:down

DROP TABLE IF EXISTS manual_server_starts;
