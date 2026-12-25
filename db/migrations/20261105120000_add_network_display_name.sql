-- migrate:up

-- The network's display name. name keeps holding the network's slug.
ALTER TABLE mc_networks ADD COLUMN display_name TEXT;

-- Copy the names of existing networks from their organizations. The
-- organization table belongs to the auth service and only exists where it
-- shares this database.
DO $$
BEGIN
    IF to_regclass('public.organization') IS NOT NULL THEN
        UPDATE mc_networks n
        SET display_name = o.name
        FROM public.organization o
        -- metadata is text, and casting a row that isn't JSON to jsonb would
        -- fail the whole migration, so a pattern finds networkId instead.
        WHERE substring(o.metadata FROM '"networkId"\s*:\s*"([^"]+)"') = n.id::text;
    END IF;
END $$;

-- migrate:down

ALTER TABLE mc_networks DROP COLUMN display_name;
