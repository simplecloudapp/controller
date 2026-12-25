-- migrate:up

ALTER TABLE plugins
    DROP CONSTRAINT plugins_mc_network_id_name_key,
    ADD CONSTRAINT plugins_mc_network_id_name_source_key
        UNIQUE (mc_network_id, name, source_type, source_value);

-- migrate:down

ALTER TABLE plugins
    DROP CONSTRAINT plugins_mc_network_id_name_source_key,
    ADD CONSTRAINT plugins_mc_network_id_name_key
        UNIQUE (mc_network_id, name);
