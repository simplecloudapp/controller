-- migrate:up

-- ============================================================================
-- Global Players Table (Minecraft UUID based, not network-scoped)
-- ============================================================================
CREATE TABLE global_players (
    id UUID PRIMARY KEY,  -- This IS the Minecraft UUID (provided by caller)
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- ============================================================================
-- Player Profiles Table (Name/Skin History - Global)
-- ============================================================================
CREATE TABLE player_profiles (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    player_id UUID NOT NULL REFERENCES global_players(id) ON DELETE CASCADE,
    name VARCHAR(16) NOT NULL CHECK (length(name) >= 1 AND length(name) <= 16),
    texture TEXT,                    -- Base64 encoded skin texture
    signature TEXT,                  -- Mojang signature
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Fast lookup by player ID (for listing all profiles)
CREATE INDEX idx_player_profiles_player_id ON player_profiles(player_id);
-- Fast latest profile lookup (player_id + created_at DESC) - covers GetLatestPlayerProfile
CREATE INDEX idx_player_profiles_latest ON player_profiles(player_id, created_at DESC);
-- Case-insensitive name search - covers FindPlayerByName queries
CREATE INDEX idx_player_profiles_name_lower ON player_profiles(LOWER(name));

-- ============================================================================
-- Network Players Table (Per-Network Relationship)
-- ============================================================================
CREATE TABLE network_players (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    network_id UUID NOT NULL REFERENCES mc_networks(id) ON DELETE CASCADE,
    player_id UUID NOT NULL REFERENCES global_players(id) ON DELETE CASCADE,
    first_seen TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    online_time_seconds BIGINT NOT NULL DEFAULT 0 CHECK (online_time_seconds >= 0),
    properties JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT network_players_network_player_unique UNIQUE(network_id, player_id)
);

-- Note: UNIQUE(network_id, player_id) creates composite index, covers network_id lookups
-- Index for player-centric queries (e.g., "which networks has this player joined?")
CREATE INDEX idx_network_players_player_id ON network_players(player_id);
-- Recent players list - covers ListNetworkPlayers with ORDER BY last_seen
CREATE INDEX idx_network_players_last_seen ON network_players(network_id, last_seen DESC);
-- Leaderboards by online time - covers GetTopPlayersByOnlineTime
CREATE INDEX idx_network_players_online_time ON network_players(network_id, online_time_seconds DESC);
-- JSONB property queries - covers property-based filtering
CREATE INDEX idx_network_players_properties ON network_players USING GIN (properties);

-- ============================================================================
-- Player Sessions Table (Per-Network Session Tracking)
-- ============================================================================
CREATE TABLE player_sessions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    network_id UUID NOT NULL REFERENCES mc_networks(id) ON DELETE CASCADE,
    player_id UUID NOT NULL REFERENCES global_players(id) ON DELETE CASCADE,
    address_hash VARCHAR(64),        -- Hashed IP for privacy
    client_version INT,
    online_mode BOOLEAN NOT NULL DEFAULT true,
    login_time TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    logout_time TIMESTAMPTZ,         -- NULL if still online
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT player_sessions_logout_after_login CHECK (logout_time IS NULL OR logout_time >= login_time)
);

-- Session lookups by network (e.g., "all sessions for this network")
CREATE INDEX idx_player_sessions_network_id ON player_sessions(network_id);
-- Session lookups by player (e.g., "all sessions for this player across networks")
CREATE INDEX idx_player_sessions_player_id ON player_sessions(player_id);
-- Session history lookup - covers ListPlayerSessions with ORDER BY login_time
CREATE INDEX idx_player_sessions_history ON player_sessions(network_id, player_id, login_time DESC);
-- Active sessions partial index - fast online checks with minimal storage
CREATE INDEX idx_player_sessions_active ON player_sessions(network_id, player_id) WHERE logout_time IS NULL;

-- ============================================================================
-- Player Client Settings Table (Per-Session)
-- ============================================================================
CREATE TABLE player_client_settings (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    session_id UUID NOT NULL UNIQUE REFERENCES player_sessions(id) ON DELETE CASCADE,
    chat_mode VARCHAR(20) NOT NULL DEFAULT 'ENABLED' CHECK (chat_mode IN ('ENABLED', 'COMMANDS_ONLY', 'HIDDEN')),
    locale VARCHAR(10),
    main_hand VARCHAR(10) NOT NULL DEFAULT 'RIGHT' CHECK (main_hand IN ('LEFT', 'RIGHT')),
    view_distance INT CHECK (view_distance IS NULL OR (view_distance >= 2 AND view_distance <= 32)),
    chat_colors BOOLEAN NOT NULL DEFAULT true,
    client_listing_allowed BOOLEAN NOT NULL DEFAULT true,
    skin_parts JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Note: No explicit index needed on session_id - UNIQUE constraint creates one automatically

-- migrate:down

DROP TABLE IF EXISTS player_client_settings;
DROP TABLE IF EXISTS player_sessions;
DROP TABLE IF EXISTS network_players;
DROP TABLE IF EXISTS player_profiles;
DROP TABLE IF EXISTS global_players;
