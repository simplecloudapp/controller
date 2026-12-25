-- migrate:up

UPDATE server_groups
SET priority = 0
WHERE priority IS NULL;

UPDATE persistent_servers
SET priority = 0
WHERE priority IS NULL;

ALTER TABLE server_groups
    ALTER COLUMN priority SET DEFAULT 0,
    ALTER COLUMN priority SET NOT NULL;

ALTER TABLE persistent_servers
    ALTER COLUMN priority SET DEFAULT 0,
    ALTER COLUMN priority SET NOT NULL;

-- migrate:down

ALTER TABLE server_groups
    ALTER COLUMN priority DROP NOT NULL,
    ALTER COLUMN priority DROP DEFAULT;

ALTER TABLE persistent_servers
    ALTER COLUMN priority DROP NOT NULL,
    ALTER COLUMN priority DROP DEFAULT;
