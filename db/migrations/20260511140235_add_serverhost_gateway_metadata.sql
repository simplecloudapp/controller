-- migrate:up
ALTER TABLE serverhosts
    ADD COLUMN serverhost_gateway_slug TEXT,
    ADD COLUMN serverhost_gateway_last_connected_at TIMESTAMP WITH TIME ZONE;

UPDATE serverhosts
SET serverhost_gateway_slug = replace(id::text, '-', '')
WHERE serverhost_gateway_slug IS NULL;

ALTER TABLE serverhosts
    ALTER COLUMN serverhost_gateway_slug SET NOT NULL,
    ADD CONSTRAINT serverhosts_mc_network_id_gateway_slug_key UNIQUE (mc_network_id, serverhost_gateway_slug),
    ADD CONSTRAINT serverhosts_gateway_slug_format CHECK (serverhost_gateway_slug ~ '^[a-z0-9-]+$');

-- migrate:down
ALTER TABLE serverhosts
    DROP CONSTRAINT IF EXISTS serverhosts_gateway_slug_format,
    DROP CONSTRAINT IF EXISTS serverhosts_mc_network_id_gateway_slug_key,
    DROP COLUMN IF EXISTS serverhost_gateway_last_connected_at,
    DROP COLUMN IF EXISTS serverhost_gateway_slug;
