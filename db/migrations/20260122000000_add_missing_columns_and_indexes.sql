-- migrate:up

-- Add missing 'active' column to mc_network_passwords (referenced in queries but missing from schema)
ALTER TABLE mc_network_passwords ADD COLUMN active boolean DEFAULT true NOT NULL;

-- Add missing 'last_activity' column to servers (referenced in UpdateServerIpAndPort query)
ALTER TABLE servers ADD COLUMN last_activity timestamp with time zone;

-- Add composite index for servers filtered by network and state
-- Used by: GetServersForNetworkAndState, GetServersForNetworksAndState, ListServersWithFilters
CREATE INDEX idx_servers_mc_network_state ON servers (mc_network_id, state);

-- Add composite index for servers filtered by network and server_group
-- Used by: ListServersByServerGroup, ListServersWithFilters
CREATE INDEX idx_servers_mc_network_group ON servers (mc_network_id, server_group_id);

-- Add partial index for active (non-stopped) servers
-- Optimizes: GetActiveServersForNetwork, GetServerhostUsageCount, GetNetworkStats, GetActiveServerIDs
CREATE INDEX idx_servers_active ON servers (mc_network_id, server_group_id, numerical_id)
WHERE state != 'STOPPED';

-- migrate:down

DROP INDEX IF EXISTS idx_servers_active;
DROP INDEX IF EXISTS idx_servers_mc_network_group;
DROP INDEX IF EXISTS idx_servers_mc_network_state;
ALTER TABLE servers DROP COLUMN IF EXISTS last_activity;
ALTER TABLE mc_network_passwords DROP COLUMN IF EXISTS active;
