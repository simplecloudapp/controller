-- migrate:up

CREATE TABLE IF NOT EXISTS network_encryption_keys
(
    mc_network_id              UUID PRIMARY KEY,
    public_key_pem             TEXT        NOT NULL,
    key_fingerprint            TEXT        NOT NULL,
    generated_by_serverhost_id UUID,
    created_at                 TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT fk_network_encryption_keys_network
        FOREIGN KEY (mc_network_id) REFERENCES mc_networks (id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS network_secrets
(
    id              UUID PRIMARY KEY     DEFAULT gen_random_uuid(),
    mc_network_id   UUID        NOT NULL,
    secret_key      TEXT        NOT NULL,
    encrypted_value TEXT        NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT fk_network_secrets_network
        FOREIGN KEY (mc_network_id) REFERENCES mc_networks (id) ON DELETE CASCADE,
    CONSTRAINT uq_network_secrets_network_key UNIQUE (mc_network_id, secret_key)
);

CREATE INDEX IF NOT EXISTS idx_network_secrets_network
    ON network_secrets (mc_network_id);

-- migrate:down

DROP TABLE IF EXISTS network_secrets;
DROP TABLE IF EXISTS network_encryption_keys;
