-- migrate:up transaction:false
-- Logins keep client_version current from now on. This fills it once, from the
-- latest session, for players seen in the last 30 days; older ones get it with
-- their next login. Each batch commits, so a login waits for one batch at most.
-- Safe to run again: it only touches players without a version. Must stay a
-- single statement, because COMMIT needs to run outside a transaction.
DO $$
DECLARE
    batch UUID[];
BEGIN
    FOR batch IN
        SELECT array_agg(id)
        FROM (
            SELECT id, (row_number() OVER () - 1) / 200 AS batch_number
            FROM network_players
            WHERE client_version IS NULL
              AND last_seen >= NOW() - INTERVAL '30 days'
        ) numbered
        GROUP BY batch_number
    LOOP
        UPDATE network_players np
        SET client_version = (
            SELECT ps.client_version
            FROM player_sessions ps
            WHERE ps.network_id = np.network_id
              AND ps.player_id = np.player_id
            ORDER BY ps.login_time DESC
            LIMIT 1
        )
        WHERE np.id = ANY(batch)
          AND np.client_version IS NULL;
        COMMIT;
    END LOOP;
END
$$;

-- migrate:down
