-- migrate:up

ALTER TABLE serverhosts
    ADD COLUMN IF NOT EXISTS targeted_version TEXT,
    ADD COLUMN IF NOT EXISTS auto_update_targeted_version BOOLEAN NOT NULL DEFAULT TRUE;

-- migrate:down

ALTER TABLE serverhosts
    DROP COLUMN IF EXISTS auto_update_targeted_version,
    DROP COLUMN IF EXISTS targeted_version;
