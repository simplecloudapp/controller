-- migrate:up transaction:false
CREATE INDEX CONCURRENTLY idx_network_players_first_seen
    ON network_players (network_id, first_seen DESC);

-- migrate:down transaction:false
DROP INDEX CONCURRENTLY IF EXISTS idx_network_players_first_seen;
