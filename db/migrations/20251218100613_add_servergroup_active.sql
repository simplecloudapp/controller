-- migrate:up
ALTER TABLE server_groups ADD COLUMN active boolean DEFAULT true NOT NULL;
CREATE INDEX idx_server_groups_active ON server_groups USING btree (active);

-- migrate:down
DROP INDEX IF EXISTS idx_server_groups_active;
ALTER TABLE server_groups DROP COLUMN IF EXISTS active;
