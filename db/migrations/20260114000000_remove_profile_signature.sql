-- migrate:up

-- Remove signature column from player_profiles
-- The signature was used for Mojang skin verification but is not needed
-- as the proxy already validates skins before sending to the controller
ALTER TABLE player_profiles DROP COLUMN IF EXISTS signature;

-- migrate:down

ALTER TABLE player_profiles ADD COLUMN signature text;
