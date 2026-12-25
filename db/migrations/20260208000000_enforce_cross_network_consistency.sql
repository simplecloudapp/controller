-- migrate:up

-- Add composite uniqueness so cross-resource references can enforce matching mc_network_id.
ALTER TABLE blueprints
    ADD CONSTRAINT blueprints_id_mc_network_id_key UNIQUE (id, mc_network_id);

ALTER TABLE plugins
    ADD CONSTRAINT plugins_id_mc_network_id_key UNIQUE (id, mc_network_id);

ALTER TABLE server_groups
    ADD CONSTRAINT server_groups_id_mc_network_id_key UNIQUE (id, mc_network_id);

ALTER TABLE serverhosts
    ADD CONSTRAINT serverhosts_id_mc_network_id_key UNIQUE (id, mc_network_id);

ALTER TABLE persistent_servers
    ADD CONSTRAINT persistent_servers_id_mc_network_id_key UNIQUE (id, mc_network_id);

-- Replace id-only foreign keys with composite foreign keys that include mc_network_id.
ALTER TABLE persistent_servers
    DROP CONSTRAINT persistent_servers_blueprint_id_fkey,
    DROP CONSTRAINT persistent_servers_serverhost_id_fkey,
    ADD CONSTRAINT persistent_servers_blueprint_id_fkey
        FOREIGN KEY (blueprint_id, mc_network_id) REFERENCES blueprints(id, mc_network_id),
    ADD CONSTRAINT persistent_servers_serverhost_id_fkey
        FOREIGN KEY (serverhost_id, mc_network_id) REFERENCES serverhosts(id, mc_network_id);

ALTER TABLE server_groups
    DROP CONSTRAINT server_groups_blueprint_id_fkey,
    ADD CONSTRAINT server_groups_blueprint_id_fkey
        FOREIGN KEY (blueprint_id, mc_network_id) REFERENCES blueprints(id, mc_network_id);

ALTER TABLE servers
    DROP CONSTRAINT servers_persistent_server_id_fkey,
    DROP CONSTRAINT servers_server_group_id_fkey,
    DROP CONSTRAINT servers_serverhost_id_fkey,
    ADD CONSTRAINT servers_persistent_server_id_fkey
        FOREIGN KEY (persistent_server_id, mc_network_id) REFERENCES persistent_servers(id, mc_network_id),
    ADD CONSTRAINT servers_server_group_id_fkey
        FOREIGN KEY (server_group_id, mc_network_id) REFERENCES server_groups(id, mc_network_id),
    ADD CONSTRAINT servers_serverhost_id_fkey
        FOREIGN KEY (serverhost_id, mc_network_id) REFERENCES serverhosts(id, mc_network_id);

ALTER TABLE plugin_assignments
    DROP CONSTRAINT plugin_assignments_plugin_id_fkey,
    DROP CONSTRAINT plugin_assignments_server_group_id_fkey,
    DROP CONSTRAINT plugin_assignments_persistent_server_id_fkey,
    ADD CONSTRAINT plugin_assignments_plugin_id_fkey
        FOREIGN KEY (plugin_id, mc_network_id) REFERENCES plugins(id, mc_network_id) ON DELETE CASCADE,
    ADD CONSTRAINT plugin_assignments_server_group_id_fkey
        FOREIGN KEY (server_group_id, mc_network_id) REFERENCES server_groups(id, mc_network_id) ON DELETE CASCADE,
    ADD CONSTRAINT plugin_assignments_persistent_server_id_fkey
        FOREIGN KEY (persistent_server_id, mc_network_id) REFERENCES persistent_servers(id, mc_network_id) ON DELETE CASCADE;

-- migrate:down

ALTER TABLE plugin_assignments
    DROP CONSTRAINT plugin_assignments_plugin_id_fkey,
    DROP CONSTRAINT plugin_assignments_server_group_id_fkey,
    DROP CONSTRAINT plugin_assignments_persistent_server_id_fkey,
    ADD CONSTRAINT plugin_assignments_plugin_id_fkey
        FOREIGN KEY (plugin_id) REFERENCES plugins(id) ON DELETE CASCADE,
    ADD CONSTRAINT plugin_assignments_server_group_id_fkey
        FOREIGN KEY (server_group_id) REFERENCES server_groups(id) ON DELETE CASCADE,
    ADD CONSTRAINT plugin_assignments_persistent_server_id_fkey
        FOREIGN KEY (persistent_server_id) REFERENCES persistent_servers(id) ON DELETE CASCADE;

ALTER TABLE servers
    DROP CONSTRAINT servers_persistent_server_id_fkey,
    DROP CONSTRAINT servers_server_group_id_fkey,
    DROP CONSTRAINT servers_serverhost_id_fkey,
    ADD CONSTRAINT servers_persistent_server_id_fkey
        FOREIGN KEY (persistent_server_id) REFERENCES persistent_servers(id),
    ADD CONSTRAINT servers_server_group_id_fkey
        FOREIGN KEY (server_group_id) REFERENCES server_groups(id),
    ADD CONSTRAINT servers_serverhost_id_fkey
        FOREIGN KEY (serverhost_id) REFERENCES serverhosts(id);

ALTER TABLE server_groups
    DROP CONSTRAINT server_groups_blueprint_id_fkey,
    ADD CONSTRAINT server_groups_blueprint_id_fkey
        FOREIGN KEY (blueprint_id) REFERENCES blueprints(id);

ALTER TABLE persistent_servers
    DROP CONSTRAINT persistent_servers_blueprint_id_fkey,
    DROP CONSTRAINT persistent_servers_serverhost_id_fkey,
    ADD CONSTRAINT persistent_servers_blueprint_id_fkey
        FOREIGN KEY (blueprint_id) REFERENCES blueprints(id),
    ADD CONSTRAINT persistent_servers_serverhost_id_fkey
        FOREIGN KEY (serverhost_id) REFERENCES serverhosts(id);

ALTER TABLE persistent_servers
    DROP CONSTRAINT persistent_servers_id_mc_network_id_key;

ALTER TABLE serverhosts
    DROP CONSTRAINT serverhosts_id_mc_network_id_key;

ALTER TABLE server_groups
    DROP CONSTRAINT server_groups_id_mc_network_id_key;

ALTER TABLE plugins
    DROP CONSTRAINT plugins_id_mc_network_id_key;

ALTER TABLE blueprints
    DROP CONSTRAINT blueprints_id_mc_network_id_key;
