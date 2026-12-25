-- ============================================================================
-- Global Players Queries
-- Note: global_players.id IS the Minecraft UUID (no separate unique_id)
-- ============================================================================

-- name: CreateGlobalPlayer :one
INSERT INTO global_players (id)
VALUES ($1)
RETURNING *;

-- name: GetGlobalPlayer :one
SELECT * FROM global_players
WHERE id = $1
LIMIT 1;

-- name: UpsertGlobalPlayer :one
INSERT INTO global_players (id)
VALUES ($1)
ON CONFLICT (id) DO UPDATE SET
    updated_at = NOW()
RETURNING *;

-- ============================================================================
-- Player Profiles Queries (Name/Skin History)
-- ============================================================================

-- Profiles are reported by a network's proxies and are not verified, so a
-- network sees only the rows its own logins recorded, plus rows without a
-- network (network_id IS NULL): rows from before profiles carried a network,
-- and rows that older controllers write during a rollout. Every query that
-- reads player_profiles must apply that same filter;
-- internal/architecture/player_profile_scope_guard_test.go enforces it.

-- name: CreatePlayerProfile :one
INSERT INTO player_profiles (player_id, network_id, name, texture)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- The Network*PlayerProfile queries serve a network's API callers. They return
-- nothing unless the player has joined that network, so a network cannot read
-- the history of a player it never saw. Joining is not verified: a proxy that
-- reports a login for a player's UUID joins the player to its network, and the
-- network can then read the player's rows without a network.

-- name: ListNetworkPlayerProfiles :many
SELECT pp.* FROM player_profiles pp
WHERE pp.player_id = sqlc.arg(player_id)
  AND (pp.network_id = sqlc.arg(network_id) OR pp.network_id IS NULL)
  AND EXISTS (
      SELECT 1 FROM network_players np
      WHERE np.network_id = sqlc.arg(network_id) AND np.player_id = pp.player_id
  )
ORDER BY pp.created_at DESC
LIMIT sqlc.arg(page_limit)::INT OFFSET sqlc.arg(page_offset)::INT;

-- name: CountNetworkPlayerProfiles :one
SELECT COUNT(*) FROM player_profiles pp
WHERE pp.player_id = sqlc.arg(player_id)
  AND (pp.network_id = sqlc.arg(network_id) OR pp.network_id IS NULL)
  AND EXISTS (
      SELECT 1 FROM network_players np
      WHERE np.network_id = sqlc.arg(network_id) AND np.player_id = pp.player_id
  );

-- name: GetLatestNetworkPlayerProfile :one
SELECT pp.* FROM player_profiles pp
WHERE pp.player_id = sqlc.arg(player_id)
  AND (pp.network_id = sqlc.arg(network_id) OR pp.network_id IS NULL)
  AND EXISTS (
      SELECT 1 FROM network_players np
      WHERE np.network_id = sqlc.arg(network_id) AND np.player_id = pp.player_id
  )
ORDER BY pp.created_at DESC
LIMIT 1;

-- On a player's first login on a network, login runs this before it creates
-- the network_players row, so unlike GetLatestNetworkPlayerProfile it does not
-- require one.
-- name: GetLatestPlayerProfileForLogin :one
SELECT * FROM player_profiles
WHERE player_id = sqlc.arg(player_id)
  AND (network_id = sqlc.arg(network_id) OR network_id IS NULL)
ORDER BY created_at DESC
LIMIT 1;

-- ============================================================================
-- Network Players Queries (Per-Network Relationship)
-- Note: player_id references global_players.id which IS the Minecraft UUID
-- ============================================================================

-- name: CreateNetworkPlayer :one
INSERT INTO network_players (network_id, player_id)
VALUES ($1, $2)
RETURNING *;

-- name: GetNetworkPlayer :one
SELECT * FROM network_players
WHERE network_id = $1 AND player_id = $2
LIMIT 1;

-- name: UpsertNetworkPlayer :one
-- Returns is_new = true if this was an INSERT (xmax = 0 means no previous version)
INSERT INTO network_players (network_id, player_id, client_version)
VALUES ($1, $2, $3)
ON CONFLICT (network_id, player_id) DO UPDATE SET
    client_version = EXCLUDED.client_version,
    last_seen = NOW(),
    updated_at = NOW()
RETURNING *, (xmax = 0) as is_new;

-- name: UpdateNetworkPlayerLastSeen :one
UPDATE network_players SET
    last_seen = NOW(),
    updated_at = NOW()
WHERE network_id = $1 AND player_id = $2
RETURNING *;

-- name: IncrementNetworkPlayerOnlineTime :one
UPDATE network_players SET
    online_time_seconds = online_time_seconds + $3,
    last_seen = NOW(),
    updated_at = NOW()
WHERE network_id = $1 AND player_id = $2
RETURNING *;

-- name: PatchNetworkPlayer :one
UPDATE network_players SET
    online_time_seconds = CASE WHEN sqlc.arg(update_online_time)::bool THEN sqlc.arg(online_time_seconds) ELSE online_time_seconds END,
    first_seen = CASE WHEN sqlc.arg(reset_first_seen)::bool THEN NOW() ELSE first_seen END,
    last_seen = CASE WHEN sqlc.arg(reset_last_seen)::bool THEN NOW() ELSE last_seen END,
    updated_at = NOW()
WHERE network_id = $1 AND player_id = $2
RETURNING *;

-- name: GetNetworkPlayerProperties :one
SELECT properties FROM network_players
WHERE network_id = $1 AND player_id = $2;

-- The three property writes lock the row before they read old_properties. A
-- write that waited for another write then reads what that write committed;
-- without the lock it reads the properties from before that write.
-- name: UpdateNetworkPlayerProperties :one
WITH locked_row AS (
    SELECT properties FROM network_players
    WHERE network_id = $1 AND player_id = $2
    FOR UPDATE
)
UPDATE network_players np SET
    properties = $3,
    updated_at = NOW()
FROM locked_row
WHERE np.network_id = $1 AND np.player_id = $2
RETURNING sqlc.embed(np), locked_row.properties AS old_properties;

-- name: PatchNetworkPlayerProperties :one
WITH locked_row AS (
    SELECT properties FROM network_players
    WHERE network_id = $1 AND player_id = $2
    FOR UPDATE
)
UPDATE network_players np SET
    properties = np.properties || $3,
    updated_at = NOW()
FROM locked_row
WHERE np.network_id = $1 AND np.player_id = $2
RETURNING sqlc.embed(np), locked_row.properties AS old_properties;

-- name: DeleteNetworkPlayerProperties :one
WITH locked_row AS (
    SELECT properties FROM network_players
    WHERE network_id = $1 AND player_id = $2
    FOR UPDATE
)
UPDATE network_players np SET
    properties = np.properties - $3::text[],
    updated_at = NOW()
FROM locked_row
WHERE np.network_id = $1 AND np.player_id = $2
RETURNING sqlc.embed(np), locked_row.properties AS old_properties;

-- Optimized list query using LATERAL join for current name (avoids N+1)
-- name: ListNetworkPlayers :many
SELECT
    np.*,
    latest_profile.name as current_name
FROM network_players np
LEFT JOIN LATERAL (
    SELECT name FROM player_profiles
    WHERE player_id = np.player_id
      AND (network_id = np.network_id OR network_id IS NULL)
    ORDER BY created_at DESC, id DESC
    LIMIT 1
) latest_profile ON true
WHERE np.network_id = $1
  AND (
      sqlc.arg(search)::TEXT = ''
      OR POSITION(LOWER(sqlc.arg(search)::TEXT) IN LOWER(COALESCE(latest_profile.name, ''))) > 0
  )
  AND (
      sqlc.arg(presence_mode)::TEXT = 'any'
      OR (
          sqlc.arg(presence_mode)::TEXT = 'include'
          AND np.player_id = ANY(COALESCE(sqlc.arg(presence_player_ids)::UUID[], '{}'))
      )
      OR (
          sqlc.arg(presence_mode)::TEXT = 'exclude'
          AND NOT (np.player_id = ANY(COALESCE(sqlc.arg(presence_player_ids)::UUID[], '{}')))
      )
  )
  AND (
      COALESCE(cardinality(sqlc.arg(filter_player_ids)::UUID[]), 0) = 0
      OR np.player_id = ANY(sqlc.arg(filter_player_ids)::UUID[])
  )
  AND (
      sqlc.narg(first_seen_from)::TIMESTAMPTZ IS NULL
      OR np.first_seen >= sqlc.narg(first_seen_from)::TIMESTAMPTZ
  )
  AND (
      sqlc.narg(first_seen_to)::TIMESTAMPTZ IS NULL
      OR np.first_seen <= sqlc.narg(first_seen_to)::TIMESTAMPTZ
  )
  AND (
      sqlc.narg(last_seen_from)::TIMESTAMPTZ IS NULL
      OR np.last_seen >= sqlc.narg(last_seen_from)::TIMESTAMPTZ
  )
  AND (
      sqlc.narg(last_seen_to)::TIMESTAMPTZ IS NULL
      OR np.last_seen <= sqlc.narg(last_seen_to)::TIMESTAMPTZ
  )
  AND (
      sqlc.narg(online_time_seconds_min)::BIGINT IS NULL
      OR np.online_time_seconds >= sqlc.narg(online_time_seconds_min)::BIGINT
  )
  AND (
      sqlc.narg(online_time_seconds_max)::BIGINT IS NULL
      OR np.online_time_seconds <= sqlc.narg(online_time_seconds_max)::BIGINT
  )
ORDER BY
    CASE WHEN sqlc.arg(sort_by)::TEXT = 'name' AND sqlc.arg(sort_order)::TEXT = 'asc' THEN LOWER(latest_profile.name) END ASC NULLS LAST,
    CASE WHEN sqlc.arg(sort_by)::TEXT = 'name' AND sqlc.arg(sort_order)::TEXT = 'desc' THEN LOWER(latest_profile.name) END DESC NULLS LAST,
    CASE WHEN sqlc.arg(sort_by)::TEXT = 'last_seen' AND sqlc.arg(sort_order)::TEXT = 'asc' THEN np.last_seen END ASC,
    CASE WHEN sqlc.arg(sort_by)::TEXT = 'last_seen' AND sqlc.arg(sort_order)::TEXT = 'desc' THEN np.last_seen END DESC,
    CASE WHEN sqlc.arg(sort_by)::TEXT = 'online_time_seconds' AND sqlc.arg(sort_order)::TEXT = 'asc' THEN np.online_time_seconds END ASC,
    CASE WHEN sqlc.arg(sort_by)::TEXT = 'online_time_seconds' AND sqlc.arg(sort_order)::TEXT = 'desc' THEN np.online_time_seconds END DESC,
    CASE WHEN sqlc.arg(sort_by)::TEXT = 'first_seen' AND sqlc.arg(sort_order)::TEXT = 'asc' THEN np.first_seen END ASC,
    CASE WHEN sqlc.arg(sort_by)::TEXT = 'first_seen' AND sqlc.arg(sort_order)::TEXT = 'desc' THEN np.first_seen END DESC,
    np.player_id ASC
LIMIT sqlc.arg(page_limit)::INT OFFSET sqlc.arg(page_offset)::INT;

-- name: ListNetworkPlayersByIDs :many
SELECT
    np.*,
    latest_profile.name as current_name
FROM network_players np
LEFT JOIN LATERAL (
    SELECT name FROM player_profiles
    WHERE player_id = np.player_id
      AND (network_id = np.network_id OR network_id IS NULL)
    ORDER BY created_at DESC
    LIMIT 1
) latest_profile ON true
WHERE np.network_id = $1
  AND np.player_id = ANY(sqlc.arg(player_ids)::UUID[])
ORDER BY np.last_seen DESC;

-- The current-name lookup lives inside the search predicate (not a join) so
-- the search-free count stays an index-only scan; the subquery is only
-- evaluated when a search term is present.
-- name: CountNetworkPlayers :one
SELECT COUNT(*) FROM network_players np
WHERE np.network_id = $1
  AND (
      sqlc.arg(search)::TEXT = ''
      OR POSITION(LOWER(sqlc.arg(search)::TEXT) IN LOWER(COALESCE((
          SELECT name FROM player_profiles
          WHERE player_id = np.player_id
            AND (network_id = np.network_id OR network_id IS NULL)
          ORDER BY created_at DESC, id DESC
          LIMIT 1
      ), ''))) > 0
  )
  AND (
      sqlc.arg(presence_mode)::TEXT = 'any'
      OR (
          sqlc.arg(presence_mode)::TEXT = 'include'
          AND np.player_id = ANY(COALESCE(sqlc.arg(presence_player_ids)::UUID[], '{}'))
      )
      OR (
          sqlc.arg(presence_mode)::TEXT = 'exclude'
          AND NOT (np.player_id = ANY(COALESCE(sqlc.arg(presence_player_ids)::UUID[], '{}')))
      )
  )
  AND (
      COALESCE(cardinality(sqlc.arg(filter_player_ids)::UUID[]), 0) = 0
      OR np.player_id = ANY(sqlc.arg(filter_player_ids)::UUID[])
  )
  AND (
      sqlc.narg(first_seen_from)::TIMESTAMPTZ IS NULL
      OR np.first_seen >= sqlc.narg(first_seen_from)::TIMESTAMPTZ
  )
  AND (
      sqlc.narg(first_seen_to)::TIMESTAMPTZ IS NULL
      OR np.first_seen <= sqlc.narg(first_seen_to)::TIMESTAMPTZ
  )
  AND (
      sqlc.narg(last_seen_from)::TIMESTAMPTZ IS NULL
      OR np.last_seen >= sqlc.narg(last_seen_from)::TIMESTAMPTZ
  )
  AND (
      sqlc.narg(last_seen_to)::TIMESTAMPTZ IS NULL
      OR np.last_seen <= sqlc.narg(last_seen_to)::TIMESTAMPTZ
  )
  AND (
      sqlc.narg(online_time_seconds_min)::BIGINT IS NULL
      OR np.online_time_seconds >= sqlc.narg(online_time_seconds_min)::BIGINT
  )
  AND (
      sqlc.narg(online_time_seconds_max)::BIGINT IS NULL
      OR np.online_time_seconds <= sqlc.narg(online_time_seconds_max)::BIGINT
  );

-- name: PlayerExistsOnNetwork :one
SELECT EXISTS (
    SELECT 1 FROM network_players
    WHERE network_id = $1 AND player_id = $2
) as exists;

-- ============================================================================
-- Player Sessions Queries
-- ============================================================================

-- name: CreatePlayerSession :one
INSERT INTO player_sessions (network_id, player_id, address_hash, client_version, online_mode, login_time)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- Create session with specific ID (for consistency with Redis session ID)
-- name: CreatePlayerSessionWithID :one
INSERT INTO player_sessions (id, network_id, player_id, address_hash, client_version, online_mode, login_time)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: GetPlayerSession :one
SELECT * FROM player_sessions
WHERE id = $1
LIMIT 1;

-- name: GetActiveSessionByID :one
SELECT * FROM player_sessions
WHERE id = $1 AND logout_time IS NULL
LIMIT 1;

-- name: GetActiveSessionForPlayer :one
SELECT * FROM player_sessions
WHERE network_id = $1 AND player_id = $2 AND logout_time IS NULL
ORDER BY login_time DESC
LIMIT 1;

-- name: EndPlayerSession :one
UPDATE player_sessions SET
    logout_time = NOW(),
    updated_at = NOW()
WHERE id = $1
RETURNING *;

-- name: EndPlayerSessionByPlayer :one
UPDATE player_sessions SET
    logout_time = NOW(),
    updated_at = NOW()
WHERE network_id = $1 AND player_id = $2 AND logout_time IS NULL
RETURNING *;

-- name: ListPlayerSessions :many
SELECT * FROM player_sessions
WHERE network_id = $1 AND player_id = $2
ORDER BY login_time DESC
LIMIT $3 OFFSET $4;

-- name: CountPlayerSessions :one
SELECT COUNT(*) FROM player_sessions
WHERE network_id = $1 AND player_id = $2;

-- Counts the players seen since the given time by the client version of their
-- latest login. A version that was not recorded counts as 0.
-- name: CountPlayersByClientVersion :many
SELECT
    COALESCE(client_version, 0)::INT AS client_version,
    COUNT(*) AS player_count
FROM network_players
WHERE network_id = sqlc.arg(network_id)
  AND last_seen >= sqlc.arg(since)::TIMESTAMPTZ
GROUP BY 1
ORDER BY player_count DESC, client_version DESC;

-- name: GetPlayerOnlineTime :one
SELECT online_time_seconds FROM network_players
WHERE network_id = $1 AND player_id = $2;

-- Get orphaned sessions (for crash recovery)
-- Sessions that are still "active" (no logout_time) but older than threshold
-- name: GetOrphanedSessions :many
SELECT ps.*
FROM player_sessions ps
WHERE ps.logout_time IS NULL
  AND ps.login_time < $1
ORDER BY ps.login_time ASC
LIMIT $2;

-- Close orphaned sessions in bulk
-- name: CloseOrphanedSessions :exec
UPDATE player_sessions SET
    logout_time = NOW(),
    updated_at = NOW()
WHERE logout_time IS NULL
  AND login_time < $1;

-- ============================================================================
-- Player Client Settings Queries
-- ============================================================================

-- name: CreatePlayerClientSettings :one
INSERT INTO player_client_settings (session_id, chat_mode, locale, main_hand, view_distance, chat_colors, client_listing_allowed, skin_parts)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING *;

-- name: GetPlayerClientSettings :one
SELECT * FROM player_client_settings
WHERE session_id = $1
LIMIT 1;

-- name: UpsertPlayerClientSettings :one
INSERT INTO player_client_settings (session_id, chat_mode, locale, main_hand, view_distance, chat_colors, client_listing_allowed, skin_parts)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (session_id) DO UPDATE SET
    chat_mode = EXCLUDED.chat_mode,
    locale = EXCLUDED.locale,
    main_hand = EXCLUDED.main_hand,
    view_distance = EXCLUDED.view_distance,
    chat_colors = EXCLUDED.chat_colors,
    client_listing_allowed = EXCLUDED.client_listing_allowed,
    skin_parts = EXCLUDED.skin_parts,
    updated_at = NOW()
RETURNING *;

-- ============================================================================
-- Combined Lookup Queries (Optimized)
-- ============================================================================

-- Get full player data with latest profile for a network
-- name: GetPlayerWithProfile :one
SELECT
    np.*,
    gp.created_at as global_created_at,
    pp.name as current_name,
    pp.texture as current_texture
FROM network_players np
JOIN global_players gp ON np.player_id = gp.id
LEFT JOIN LATERAL (
    SELECT name, texture FROM player_profiles
    WHERE player_id = gp.id
      AND (network_id = np.network_id OR network_id IS NULL)
    ORDER BY created_at DESC
    LIMIT 1
) pp ON true
WHERE np.network_id = $1 AND np.player_id = $2
LIMIT 1;

-- Get player by name on a specific network
-- name: GetPlayerByNameOnNetwork :one
SELECT
    np.*,
    pp.name as current_name
FROM network_players np
JOIN player_profiles pp ON pp.player_id = np.player_id
    AND (pp.network_id = np.network_id OR pp.network_id IS NULL)
WHERE np.network_id = $1 AND LOWER(pp.name) = LOWER($2)
ORDER BY pp.created_at DESC
LIMIT 1;
