-- migrate:up

ALTER TABLE plugin_assignments
    ADD COLUMN version TEXT,
    ADD COLUMN required BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE plugin_collections (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mc_network_id UUID NOT NULL REFERENCES mc_networks(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (mc_network_id, name),
    UNIQUE (id, mc_network_id)
);

CREATE TABLE plugin_collection_plugins (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mc_network_id UUID NOT NULL REFERENCES mc_networks(id) ON DELETE CASCADE,
    plugin_collection_id UUID NOT NULL,
    plugin_id UUID NOT NULL,
    version TEXT,
    required BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (plugin_collection_id, plugin_id),
    FOREIGN KEY (plugin_collection_id, mc_network_id) REFERENCES plugin_collections(id, mc_network_id) ON DELETE CASCADE,
    FOREIGN KEY (plugin_id, mc_network_id) REFERENCES plugins(id, mc_network_id) ON DELETE CASCADE
);

CREATE TABLE plugin_collection_assignments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mc_network_id UUID NOT NULL REFERENCES mc_networks(id) ON DELETE CASCADE,
    plugin_collection_id UUID NOT NULL,
    server_group_id UUID,
    persistent_server_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT plugin_collection_assignments_target_check CHECK (
        (server_group_id IS NOT NULL AND persistent_server_id IS NULL) OR
        (server_group_id IS NULL AND persistent_server_id IS NOT NULL)
    ),
    UNIQUE (plugin_collection_id, server_group_id),
    UNIQUE (plugin_collection_id, persistent_server_id),
    FOREIGN KEY (plugin_collection_id, mc_network_id) REFERENCES plugin_collections(id, mc_network_id) ON DELETE CASCADE,
    FOREIGN KEY (server_group_id, mc_network_id) REFERENCES server_groups(id, mc_network_id) ON DELETE CASCADE,
    FOREIGN KEY (persistent_server_id, mc_network_id) REFERENCES persistent_servers(id, mc_network_id) ON DELETE CASCADE
);

CREATE INDEX idx_plugin_collection_assignments_mc_network_id ON plugin_collection_assignments(mc_network_id);
CREATE INDEX idx_plugin_collection_assignments_plugin_collection_id ON plugin_collection_assignments(plugin_collection_id);
CREATE INDEX idx_plugin_collection_assignments_server_group_id ON plugin_collection_assignments(server_group_id);
CREATE INDEX idx_plugin_collection_assignments_persistent_server_id ON plugin_collection_assignments(persistent_server_id);
CREATE INDEX idx_plugin_collection_plugins_mc_network_id ON plugin_collection_plugins(mc_network_id);
CREATE INDEX idx_plugin_collection_plugins_plugin_collection_id ON plugin_collection_plugins(plugin_collection_id);
CREATE INDEX idx_plugin_collection_plugins_plugin_id ON plugin_collection_plugins(plugin_id);
CREATE INDEX idx_plugin_collections_mc_network_id ON plugin_collections(mc_network_id);

-- migrate:down

DROP TABLE IF EXISTS plugin_collection_assignments;
DROP TABLE IF EXISTS plugin_collection_plugins;
DROP TABLE IF EXISTS plugin_collections;

ALTER TABLE plugin_assignments
    DROP COLUMN IF EXISTS required,
    DROP COLUMN IF EXISTS version;
