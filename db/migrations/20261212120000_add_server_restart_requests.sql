-- migrate:up

CREATE TABLE server_restart_requests (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL CHECK (btrim(name) <> ''),
    cutoff TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    cancelled_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    excluded_network_ids UUID[] NOT NULL DEFAULT '{}'
        CHECK (array_position(excluded_network_ids, NULL) IS NULL),
    -- A daily stop window in German time, start inclusive, end exclusive.
    -- An end before the start crosses midnight. Both NULL: around the clock.
    window_start TIME WITHOUT TIME ZONE DEFAULT TIME '00:00',
    window_end TIME WITHOUT TIME ZONE DEFAULT TIME '06:00',
    CONSTRAINT server_restart_requests_cutoff_check CHECK (cutoff <= created_at),
    CONSTRAINT server_restart_requests_window_pair_check
        CHECK ((window_start IS NULL) = (window_end IS NULL)),
    -- TIME accepts 24:00, which would make 00:00 and 24:00 two names for one bound.
    CONSTRAINT server_restart_requests_window_bounds_check
        CHECK (window_start <> window_end AND window_start < TIME '24:00' AND window_end < TIME '24:00')
);

-- A short heartbeat outage must not finish a restart. Count an unassigned
-- network for an hour, but require a recent heartbeat from the host to stop.
CREATE VIEW server_restart_instances AS
SELECT
    servers.id,
    servers.mc_network_id,
    servers.created_at,
    servers.state,
    (
        mc_networks.assigned_controller_id IS NOT NULL
        AND serverhosts.id IS NOT NULL
        AND serverhosts.deactivated_at IS NULL
        AND serverhosts.last_keep_alive > now() - INTERVAL '1 minute'
    ) AS reachable
FROM servers
JOIN mc_networks ON mc_networks.id = servers.mc_network_id
LEFT JOIN serverhosts ON serverhosts.id = servers.serverhost_id
WHERE servers.state IN ('STARTING', 'AVAILABLE', 'INGAME', 'STOPPING')
  AND (mc_networks.assigned_controller_id IS NOT NULL OR EXISTS (
      SELECT 1 FROM serverhosts AS host
      WHERE host.mc_network_id = mc_networks.id
        AND host.last_keep_alive > now() - INTERVAL '1 hour'
  ));

-- Local wall-clock time: on DST change days a window may last an hour more
-- or less, and a window inside the skipped hour does not open that day.
CREATE FUNCTION server_restart_window_contains(
    window_start TIME WITHOUT TIME ZONE,
    window_end TIME WITHOUT TIME ZONE,
    moment TIMESTAMPTZ
) RETURNS BOOLEAN
    LANGUAGE sql STABLE
    AS $$
SELECT window_start IS NULL OR CASE
    WHEN window_start < window_end THEN local_time >= window_start AND local_time < window_end
    ELSE local_time >= window_start OR local_time < window_end
END
FROM (SELECT (moment AT TIME ZONE 'Europe/Berlin')::time AS local_time) AS berlin
$$;

-- migrate:down

DROP FUNCTION server_restart_window_contains(TIME WITHOUT TIME ZONE, TIME WITHOUT TIME ZONE, TIMESTAMPTZ);
DROP VIEW server_restart_instances;
DROP TABLE server_restart_requests;
