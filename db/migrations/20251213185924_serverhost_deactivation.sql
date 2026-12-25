-- migrate:up

-- Add deactivated_at column to serverhosts table
-- NULL means the server host is active/enabled
-- Non-NULL timestamp means the server host is deactivated
ALTER TABLE serverhosts
    ADD COLUMN IF NOT EXISTS deactivated_at TIMESTAMPTZ DEFAULT NULL;

-- Add started_at column to track when server host process started
-- Used for auto-reactivation logic when server host restarts
ALTER TABLE serverhosts
    ADD COLUMN IF NOT EXISTS started_at TIMESTAMPTZ DEFAULT NULL;

-- Create index for efficient querying of deactivated hosts
CREATE INDEX IF NOT EXISTS idx_serverhosts_deactivated_at
    ON serverhosts (deactivated_at);

-- Create index for started_at for auto-reactivation logic
CREATE INDEX IF NOT EXISTS idx_serverhosts_started_at
    ON serverhosts (started_at);

-- migrate:down

DROP INDEX IF EXISTS idx_serverhosts_started_at;
DROP INDEX IF EXISTS idx_serverhosts_deactivated_at;

ALTER TABLE serverhosts
DROP COLUMN IF EXISTS started_at;

ALTER TABLE serverhosts
DROP COLUMN IF EXISTS deactivated_at;
