-- migrate:up

-- The index names below are matched by uniqueConstraint in internal/web/server_names.go
-- to translate unique violations into HTTP 409 responses.

ALTER TABLE server_groups
    DROP CONSTRAINT server_groups_mc_network_id_name_key;

ALTER TABLE persistent_servers
    DROP CONSTRAINT persistent_servers_mc_network_id_name_key;

CREATE UNIQUE INDEX server_groups_mc_network_id_lower_name_key
    ON server_groups (mc_network_id, lower(name));

CREATE UNIQUE INDEX persistent_servers_mc_network_id_lower_name_key
    ON persistent_servers (mc_network_id, lower(name));

-- migrate:down

DROP INDEX persistent_servers_mc_network_id_lower_name_key;
DROP INDEX server_groups_mc_network_id_lower_name_key;

ALTER TABLE persistent_servers
    ADD CONSTRAINT persistent_servers_mc_network_id_name_key
        UNIQUE (mc_network_id, name);

ALTER TABLE server_groups
    ADD CONSTRAINT server_groups_mc_network_id_name_key
        UNIQUE (mc_network_id, name);
