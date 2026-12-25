-- migrate:up

ALTER TABLE serverhosts
    ADD COLUMN IF NOT EXISTS version TEXT;

-- migrate:down

ALTER TABLE serverhosts
DROP COLUMN IF EXISTS version;
