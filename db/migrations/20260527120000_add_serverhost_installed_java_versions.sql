-- migrate:up

ALTER TABLE serverhosts
    ADD COLUMN IF NOT EXISTS installed_java_versions INTEGER[] NOT NULL DEFAULT '{}';

-- migrate:down

ALTER TABLE serverhosts
    DROP COLUMN IF EXISTS installed_java_versions;
