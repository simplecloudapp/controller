-- migrate:up

CREATE TABLE IF NOT EXISTS network_environment_variables
(
    id              UUID PRIMARY KEY     DEFAULT gen_random_uuid(),
    mc_network_id   UUID        NOT NULL,
    variable_key    TEXT        NOT NULL,
    encrypted_value TEXT        NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT fk_network_environment_variables_network
        FOREIGN KEY (mc_network_id) REFERENCES mc_networks (id) ON DELETE CASCADE,
    CONSTRAINT uq_network_environment_variables_network_key UNIQUE (mc_network_id, variable_key)
);

CREATE INDEX IF NOT EXISTS idx_network_environment_variables_network
    ON network_environment_variables (mc_network_id);

-- migrate:down

DROP TABLE IF EXISTS network_environment_variables;
