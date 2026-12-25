-- migrate:up

-- Convert all timestamp without time zone columns to timestamptz

-- blueprints table
ALTER TABLE blueprints
    ALTER COLUMN created_at TYPE timestamptz USING created_at AT TIME ZONE 'UTC',
    ALTER COLUMN updated_at TYPE timestamptz USING updated_at AT TIME ZONE 'UTC';

-- controllers table
ALTER TABLE controllers
    ALTER COLUMN created_at TYPE timestamptz USING created_at AT TIME ZONE 'UTC',
    ALTER COLUMN updated_at TYPE timestamptz USING updated_at AT TIME ZONE 'UTC';

-- mc_network_passwords table
ALTER TABLE mc_network_passwords
    ALTER COLUMN created_at TYPE timestamptz USING created_at AT TIME ZONE 'UTC',
    ALTER COLUMN updated_at TYPE timestamptz USING updated_at AT TIME ZONE 'UTC';

-- mc_networks table
ALTER TABLE mc_networks
    ALTER COLUMN created_at TYPE timestamptz USING created_at AT TIME ZONE 'UTC',
    ALTER COLUMN updated_at TYPE timestamptz USING updated_at AT TIME ZONE 'UTC';

-- persistent_servers table
ALTER TABLE persistent_servers
    ALTER COLUMN created_at TYPE timestamptz USING created_at AT TIME ZONE 'UTC',
    ALTER COLUMN updated_at TYPE timestamptz USING updated_at AT TIME ZONE 'UTC';

-- server_groups table
ALTER TABLE server_groups
    ALTER COLUMN created_at TYPE timestamptz USING created_at AT TIME ZONE 'UTC',
    ALTER COLUMN updated_at TYPE timestamptz USING updated_at AT TIME ZONE 'UTC';

-- serverhosts table
ALTER TABLE serverhosts
    ALTER COLUMN last_keep_alive TYPE timestamptz USING last_keep_alive AT TIME ZONE 'UTC',
    ALTER COLUMN created_at TYPE timestamptz USING created_at AT TIME ZONE 'UTC',
    ALTER COLUMN updated_at TYPE timestamptz USING updated_at AT TIME ZONE 'UTC';

-- servers table
ALTER TABLE servers
    ALTER COLUMN created_at TYPE timestamptz USING created_at AT TIME ZONE 'UTC',
    ALTER COLUMN updated_at TYPE timestamptz USING updated_at AT TIME ZONE 'UTC';

-- migrate:down

-- Revert all timestamptz columns back to timestamp without time zone

-- blueprints table
ALTER TABLE blueprints
    ALTER COLUMN created_at TYPE timestamp without time zone,
    ALTER COLUMN updated_at TYPE timestamp without time zone;

-- controllers table
ALTER TABLE controllers
    ALTER COLUMN created_at TYPE timestamp without time zone,
    ALTER COLUMN updated_at TYPE timestamp without time zone;

-- mc_network_passwords table
ALTER TABLE mc_network_passwords
    ALTER COLUMN created_at TYPE timestamp without time zone,
    ALTER COLUMN updated_at TYPE timestamp without time zone;

-- mc_networks table
ALTER TABLE mc_networks
    ALTER COLUMN created_at TYPE timestamp without time zone,
    ALTER COLUMN updated_at TYPE timestamp without time zone;

-- persistent_servers table
ALTER TABLE persistent_servers
    ALTER COLUMN created_at TYPE timestamp without time zone,
    ALTER COLUMN updated_at TYPE timestamp without time zone;

-- server_groups table
ALTER TABLE server_groups
    ALTER COLUMN created_at TYPE timestamp without time zone,
    ALTER COLUMN updated_at TYPE timestamp without time zone;

-- serverhosts table
ALTER TABLE serverhosts
    ALTER COLUMN last_keep_alive TYPE timestamp without time zone,
    ALTER COLUMN created_at TYPE timestamp without time zone,
    ALTER COLUMN updated_at TYPE timestamp without time zone;

-- servers table
ALTER TABLE servers
    ALTER COLUMN created_at TYPE timestamp without time zone,
    ALTER COLUMN updated_at TYPE timestamp without time zone;

