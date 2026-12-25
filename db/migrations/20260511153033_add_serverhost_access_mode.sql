-- migrate:up
ALTER TABLE serverhosts
    ADD COLUMN serverhost_access_mode TEXT NOT NULL DEFAULT 'MANAGED_GATEWAY',
    ADD COLUMN serverhost_custom_url TEXT,
    ADD CONSTRAINT serverhosts_access_mode_check CHECK (serverhost_access_mode IN ('MANAGED_GATEWAY', 'CUSTOM_DIRECT')),
    ADD CONSTRAINT serverhosts_custom_url_required_check CHECK (
        serverhost_access_mode <> 'CUSTOM_DIRECT'
        OR (serverhost_custom_url IS NOT NULL AND length(trim(serverhost_custom_url)) > 0)
    );

-- migrate:down
ALTER TABLE serverhosts
    DROP CONSTRAINT IF EXISTS serverhosts_custom_url_required_check,
    DROP CONSTRAINT IF EXISTS serverhosts_access_mode_check,
    DROP COLUMN IF EXISTS serverhost_custom_url,
    DROP COLUMN IF EXISTS serverhost_access_mode;
