-- migrate:up

ALTER TABLE server_groups
    ADD COLUMN priority integer NOT NULL DEFAULT 0;

ALTER TABLE persistent_servers
    ADD COLUMN priority integer NOT NULL DEFAULT 0;

-- migrate:down

ALTER TABLE persistent_servers
    DROP COLUMN IF EXISTS priority;

ALTER TABLE server_groups
    DROP COLUMN IF EXISTS priority;
