-- migrate:up

CREATE TABLE IF NOT EXISTS controllers
(
    id         TEXT PRIMARY KEY,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW()
    );

CREATE TABLE IF NOT EXISTS mc_networks
(
    id                     UUID PRIMARY KEY   DEFAULT gen_random_uuid(),
    name                   TEXT      NOT NULL,
    assigned_controller_id TEXT REFERENCES controllers (id),
    created_at             TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMP NOT NULL DEFAULT NOW()
    );

CREATE TABLE IF NOT EXISTS mc_network_passwords
(
    id            UUID PRIMARY KEY   DEFAULT gen_random_uuid(),
    mc_network_id UUID      NOT NULL REFERENCES mc_networks (id) ON DELETE CASCADE,
    password_hash TEXT      NOT NULL,
    name          TEXT,
    created_at    TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMP NOT NULL DEFAULT NOW()
    );

CREATE TABLE IF NOT EXISTS serverhosts
(
    id              UUID PRIMARY KEY   DEFAULT gen_random_uuid(),
    mc_network_id   UUID      NOT NULL REFERENCES mc_networks (id),
    host_name         TEXT      NOT NULL,
    maximum_memory  INT       NOT NULL,
    last_keep_alive TIMESTAMP NOT NULL DEFAULT NOW(),
    created_at      TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMP NOT NULL DEFAULT NOW(),
    UNIQUE (mc_network_id, host_name)
    );

CREATE TABLE IF NOT EXISTS blueprints
(
    id                UUID PRIMARY KEY   DEFAULT gen_random_uuid(),
    mc_network_id     UUID      NOT NULL REFERENCES mc_networks (id),
    name              TEXT      NOT NULL,
    configurator      TEXT      NOT NULL,
    minecraft_version TEXT      NOT NULL,
    server_url        TEXT      NOT NULL,
    server_software   TEXT      NOT NULL,
    software_version  TEXT      NOT NULL,
    runtime_config    JSONB     NOT NULL DEFAULT '{}',
    workflow_steps    TEXT[]    NOT NULL DEFAULT '{}',
    created_at        TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMP NOT NULL DEFAULT NOW(),
    UNIQUE (mc_network_id, name)
    );

CREATE TABLE IF NOT EXISTS server_groups
(
    id                  UUID PRIMARY KEY   DEFAULT gen_random_uuid(),
    mc_network_id       UUID      NOT NULL REFERENCES mc_networks (id),
    name                TEXT      NOT NULL,
    type                TEXT      NOT NULL,
    min_memory          INT       NOT NULL,
    max_memory          INT       NOT NULL,
    max_players         INT       NOT NULL,
    tags                TEXT[]    NOT NULL DEFAULT '{}',
    properties          JSONB     NOT NULL DEFAULT '{}',
    deployment_strategy TEXT      NOT NULL,
    deployment_config   JSONB     NOT NULL DEFAULT '{}',
    scaling_config      JSONB     NOT NULL DEFAULT '{}',
    workflows_config    JSONB     NOT NULL DEFAULT '{}',
    source_type         TEXT      NOT NULL,
    blueprint_id        UUID REFERENCES blueprints (id),
    image               TEXT,
    created_at          TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMP NOT NULL DEFAULT NOW(),
    UNIQUE (mc_network_id, name),
    CONSTRAINT server_groups_source_check CHECK (
(source_type = 'blueprint' AND blueprint_id IS NOT NULL) OR
(source_type = 'image' AND image IS NOT NULL)
    )
    );

CREATE TABLE IF NOT EXISTS persistent_servers
(
    id               UUID PRIMARY KEY   DEFAULT gen_random_uuid(),
    mc_network_id    UUID      NOT NULL REFERENCES mc_networks (id),
    name             TEXT      NOT NULL,
    type             TEXT      NOT NULL,
    min_memory       INT       NOT NULL,
    max_memory       INT       NOT NULL,
    max_players      INT       NOT NULL,
    tags             TEXT[]    NOT NULL DEFAULT '{}',
    properties       JSONB     NOT NULL DEFAULT '{}',
    serverhost_id    UUID REFERENCES serverhosts (id),
    workflows_config JSONB     NOT NULL DEFAULT '{}',
    source_type      TEXT      NOT NULL,
    blueprint_id     UUID REFERENCES blueprints (id),
    image            TEXT,
    active           BOOLEAN   NOT NULL DEFAULT true,
    created_at       TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMP NOT NULL DEFAULT NOW(),
    UNIQUE (mc_network_id, name),
    CONSTRAINT server_groups_source_check CHECK (
(source_type = 'blueprint' AND blueprint_id IS NOT NULL) OR
(source_type = 'image' AND image IS NOT NULL)
    )
    );

CREATE TABLE IF NOT EXISTS servers
(
    id            UUID PRIMARY KEY   DEFAULT gen_random_uuid(),
    mc_network_id        UUID      NOT NULL REFERENCES mc_networks (id),
    server_group_id      UUID REFERENCES server_groups (id),
    persistent_server_id UUID REFERENCES persistent_servers (id),
    serverhost_id        UUID REFERENCES serverhosts (id),
    numerical_id         INT       NOT NULL,
    ip                   TEXT,
    port                 BIGINT,
    min_memory           BIGINT    NOT NULL,
    max_memory           BIGINT    NOT NULL,
    max_players          BIGINT    NOT NULL,
    properties           JSONB     NOT NULL DEFAULT '{}',
    state                TEXT      NOT NULL DEFAULT 'PREPARING',
    created_at           TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at           TIMESTAMP NOT NULL DEFAULT NOW(),
    CONSTRAINT servers_parent_check CHECK (
(server_group_id IS NOT NULL AND persistent_server_id IS NULL) OR
(server_group_id IS NULL AND persistent_server_id IS NOT NULL)
    )
    );

CREATE UNIQUE INDEX IF NOT EXISTS idx_servers_persistent_server_id_unique
    ON servers (persistent_server_id)
    WHERE persistent_server_id IS NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS idx_servers_group_numerical_unique
    ON servers (server_group_id, numerical_id)
    WHERE server_group_id IS NOT NULL;

CREATE TABLE leader_election
(
    id                 INTEGER PRIMARY KEY DEFAULT 1,
    leader_id          VARCHAR(255)             NOT NULL,
    lease_expires      TIMESTAMP WITH TIME ZONE NOT NULL,
    last_heartbeat     TIMESTAMP WITH TIME ZONE NOT NULL,
    leader_transitions INTEGER             DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_mc_networks_assigned_controller_id
    ON mc_networks (assigned_controller_id);

CREATE INDEX IF NOT EXISTS idx_mc_network_passwords_mc_network_id
    ON mc_network_passwords (mc_network_id);

CREATE INDEX IF NOT EXISTS idx_serverhosts_mc_network_id
    ON serverhosts (mc_network_id);

CREATE INDEX IF NOT EXISTS idx_serverhosts_host_name
    ON serverhosts (host_name);

CREATE INDEX IF NOT EXISTS idx_blueprints_mc_network_id
    ON blueprints (mc_network_id);

CREATE INDEX IF NOT EXISTS idx_blueprints_name
    ON blueprints (name);

CREATE INDEX IF NOT EXISTS idx_server_groups_mc_network_id
    ON server_groups (mc_network_id);

CREATE INDEX IF NOT EXISTS idx_server_groups_name
    ON server_groups (name);

CREATE INDEX IF NOT EXISTS idx_server_groups_type
    ON server_groups (type);

CREATE INDEX IF NOT EXISTS idx_server_groups_tags
    ON server_groups USING GIN (tags);

CREATE INDEX IF NOT EXISTS idx_server_groups_blueprint_id
    ON server_groups (blueprint_id);

CREATE INDEX IF NOT EXISTS idx_persistent_servers_mc_network_id
    ON persistent_servers (mc_network_id);

CREATE INDEX IF NOT EXISTS idx_persistent_servers_name
    ON persistent_servers (name);

CREATE INDEX IF NOT EXISTS idx_persistent_servers_type
    ON persistent_servers (type);

CREATE INDEX IF NOT EXISTS idx_persistent_servers_tags
    ON persistent_servers USING GIN (tags);

CREATE INDEX IF NOT EXISTS idx_persistent_servers_serverhost_id
    ON persistent_servers (serverhost_id);

CREATE INDEX IF NOT EXISTS idx_persistent_servers_blueprint_id
    ON persistent_servers (blueprint_id);

CREATE INDEX IF NOT EXISTS idx_persistent_servers_active
    ON persistent_servers (active);

CREATE INDEX IF NOT EXISTS idx_servers_mc_network_id
    ON servers (mc_network_id);

CREATE INDEX IF NOT EXISTS idx_servers_server_group_id
    ON servers (server_group_id);

CREATE INDEX IF NOT EXISTS idx_servers_persistent_server_id
    ON servers (persistent_server_id);

CREATE INDEX IF NOT EXISTS idx_servers_serverhost_id
    ON servers (serverhost_id);

CREATE INDEX IF NOT EXISTS idx_servers_state
    ON servers (state);

CREATE INDEX IF NOT EXISTS idx_leader_election_lease_expires
    ON leader_election (lease_expires);

INSERT INTO leader_election (id, leader_id, lease_expires, last_heartbeat, leader_transitions)
VALUES (1, 'none', NOW() - INTERVAL '1 hour', NOW() - INTERVAL '1 hour', 0)
    ON CONFLICT (id) DO NOTHING;

-- migrate:down

DROP TABLE IF EXISTS servers;
DROP TABLE IF EXISTS persistent_servers;
DROP TABLE IF EXISTS server_groups;
DROP TABLE IF EXISTS blueprints;
DROP TABLE IF EXISTS serverhosts;
DROP TABLE IF EXISTS mc_network_passwords;
DROP TABLE IF EXISTS mc_networks;
DROP TABLE IF EXISTS controllers;
DROP TABLE IF EXISTS leader_election;