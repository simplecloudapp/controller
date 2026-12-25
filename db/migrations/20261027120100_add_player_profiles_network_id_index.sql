-- migrate:up transaction:false
-- Serves the ON DELETE CASCADE when a network is deleted.
CREATE INDEX CONCURRENTLY idx_player_profiles_network_id
    ON player_profiles (network_id) WHERE network_id IS NOT NULL;

-- migrate:down transaction:false
DROP INDEX CONCURRENTLY IF EXISTS idx_player_profiles_network_id;
