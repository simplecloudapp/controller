-- migrate:up

-- A profile row records the name and skin one network's proxy reported, and
-- each network sees only its own rows plus the rows without a network, for
-- players who joined it. Rows from before this column existed stay NULL, and
-- controllers without this change keep writing NULL rows until they are
-- replaced. The next login on a network records that network's own row when
-- its view differs.
ALTER TABLE player_profiles ADD COLUMN network_id UUID;

-- NOT VALID keeps this metadata-only: every existing row is NULL, so there is
-- nothing to validate, and new rows are still checked and cascade-deleted with
-- their network.
ALTER TABLE player_profiles
    ADD CONSTRAINT player_profiles_network_id_fkey
    FOREIGN KEY (network_id) REFERENCES mc_networks(id) ON DELETE CASCADE NOT VALID;

-- migrate:down

ALTER TABLE player_profiles DROP COLUMN IF EXISTS network_id;
