-- migrate:up

CREATE TABLE rolling_restarts (
    mc_network_id UUID NOT NULL REFERENCES mc_networks (id) ON DELETE CASCADE,
    server_group_id UUID NOT NULL,
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    started_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (mc_network_id, server_group_id),
    FOREIGN KEY (server_group_id, mc_network_id)
        REFERENCES server_groups (id, mc_network_id) ON DELETE CASCADE
);

-- migrate:down

DROP TABLE rolling_restarts;
