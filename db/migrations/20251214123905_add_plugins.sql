-- migrate:up

-- Create plugins table
CREATE TABLE plugins (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mc_network_id UUID NOT NULL REFERENCES mc_networks(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    source_type TEXT NOT NULL,
    source_value TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (mc_network_id, name)
);

-- Create plugin_assignments table
CREATE TABLE plugin_assignments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mc_network_id UUID NOT NULL REFERENCES mc_networks(id) ON DELETE CASCADE,
    plugin_id UUID NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
    server_group_id UUID REFERENCES server_groups(id) ON DELETE CASCADE,
    persistent_server_id UUID REFERENCES persistent_servers(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT plugin_assignments_target_check CHECK (
        (server_group_id IS NOT NULL AND persistent_server_id IS NULL) OR
        (server_group_id IS NULL AND persistent_server_id IS NOT NULL)
    ),
    UNIQUE (plugin_id, server_group_id),
    UNIQUE (plugin_id, persistent_server_id)
);

-- Create indexes for plugins
CREATE INDEX idx_plugins_mc_network_id ON plugins(mc_network_id);

-- Create indexes for plugin_assignments
CREATE INDEX idx_plugin_assignments_mc_network_id ON plugin_assignments(mc_network_id);
CREATE INDEX idx_plugin_assignments_plugin_id ON plugin_assignments(plugin_id);
CREATE INDEX idx_plugin_assignments_server_group_id ON plugin_assignments(server_group_id);
CREATE INDEX idx_plugin_assignments_persistent_server_id ON plugin_assignments(persistent_server_id);

-- migrate:down

-- Drop tables in reverse order
DROP TABLE IF EXISTS plugin_assignments;
DROP TABLE IF EXISTS plugins;
