//go:build integration

package web

import (
	"time"

	"controller-v2/internal/cache"
)

// Every row of the cases belongs to the network 0d000000-...-000000000001.
// Ids end in 01x for serverhosts, 1xx for blueprints, 2xx for servers, 3xx
// for groups and 4xx for persistent servers.
// Every fixture database has this serverhost; the seeds refer to its id.
const fixtureServerhostID = "0d000000-0000-4000-8000-000000000011"

const fixtureServerhostSeed = `
INSERT INTO serverhosts (id, mc_network_id, host_name, maximum_memory, serverhost_gateway_slug)
VALUES ('` + fixtureServerhostID + `', '` + fixtureNetworkID + `', 'host-a', 8192, 'host-a');
`

func listNetworkStateFixtureCases() []fixtureCase {
	return []fixtureCase{
		{name: "nulls-and-images", seed: nullsAndImagesSeed, metrics: map[string]cache.ServerMetrics{
			"0d000000-0000-4000-8000-000000000202": newStaleMetrics(4),
		}},
		{name: "properties", seed: propertiesSeed},
		{name: "timestamps", seed: timestampsSeed, metrics: map[string]cache.ServerMetrics{
			"0d000000-0000-4000-8000-000000000201": setLastActivity(newFreshMetrics(1), time.Date(2026, 11, 17, 11, 59, 0, 0, time.UTC)),
			"0d000000-0000-4000-8000-000000000202": setLastActivity(newFreshMetrics(2), time.Date(2026, 11, 17, 11, 59, 0, 500_000_000, time.UTC)),
			"0d000000-0000-4000-8000-000000000203": setLastActivity(newFreshMetrics(3), time.Date(2026, 11, 17, 11, 59, 0, 123_456_789, time.UTC)),
		}},
		{name: "blueprint-sources", seed: blueprintSourcesSeed},
		{name: "persistent-servers", seed: persistentServersSeed, metrics: map[string]cache.ServerMetrics{
			"0d000000-0000-4000-8000-000000000201": newFreshMetrics(7),
			"0d000000-0000-4000-8000-000000000203": newFreshMetrics(3),
			"0d000000-0000-4000-8000-000000000204": newFreshMetrics(0),
		}},
		{name: "several-groups", seed: severalGroupsSeed, metrics: map[string]cache.ServerMetrics{
			"0d000000-0000-4000-8000-000000000201": newFreshMetrics(5),
			"0d000000-0000-4000-8000-000000000202": newFreshMetrics(2),
			"0d000000-0000-4000-8000-000000000203": newFreshMetrics(9),
			"0d000000-0000-4000-8000-000000000205": newStaleMetrics(6),
		}},
	}
}

func newFreshMetrics(playerCount int64) cache.ServerMetrics {
	return cache.ServerMetrics{
		PlayerCount:  playerCount,
		CPUUsage:     12.5,
		MemoryUsage:  768.25,
		LastActivity: time.Date(2026, 11, 17, 11, 58, 30, 0, time.UTC),
		UpdatedAt:    fixtureNow.Add(-10 * time.Second),
	}
}

func newStaleMetrics(playerCount int64) cache.ServerMetrics {
	metrics := newFreshMetrics(playerCount)
	metrics.UpdatedAt = fixtureNow.Add(-10 * time.Minute)
	return metrics
}

func setLastActivity(metrics cache.ServerMetrics, lastActivity time.Time) cache.ServerMetrics {
	metrics.LastActivity = lastActivity
	return metrics
}

// A group with an image source and no blueprint, a server without address,
// serverhost or metrics, a server with stale metrics, and a blueprint no
// group uses.
const nullsAndImagesSeed = `
INSERT INTO blueprints (id, mc_network_id, name, configurator, minecraft_version, server_url, server_software, software_version, created_at, updated_at)
VALUES ('0d000000-0000-4000-8000-000000000101', '0d000000-0000-4000-8000-000000000001', 'unused', 'PAPER', '1.21', 'https://example.invalid/unused.jar', 'PAPER', '1',
        '2026-11-17 09:00:00+00', '2026-11-17 09:00:00+00');
INSERT INTO server_groups (id, mc_network_id, name, type, min_memory, max_memory, max_players, deployment_strategy, source_type, image, created_at, updated_at)
VALUES ('0d000000-0000-4000-8000-000000000301', '0d000000-0000-4000-8000-000000000001', 'lobby', 'SERVER', 512, 1024, 20, 'RECREATE', 'image', 'lobby:latest',
        '2026-11-17 09:00:00+00', '2026-11-17 09:00:00+00');
INSERT INTO servers (id, mc_network_id, server_group_id, numerical_id, min_memory, max_memory, max_players, state, created_at, updated_at)
VALUES ('0d000000-0000-4000-8000-000000000201', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', 1, 512, 1024, 20, 'QUEUED',
        '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00');
INSERT INTO servers (id, mc_network_id, server_group_id, serverhost_id, numerical_id, ip, port, min_memory, max_memory, max_players, state, created_at, updated_at)
VALUES ('0d000000-0000-4000-8000-000000000202', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', '0d000000-0000-4000-8000-000000000011',
        2, '10.0.0.2', 30002, 512, 1024, 20, 'STARTING', '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00');
`

// Empty, null, nested and HTML properties, and numbers JSON cannot carry
// exactly in a 64-bit float.
const propertiesSeed = `
INSERT INTO server_groups (id, mc_network_id, name, type, min_memory, max_memory, max_players, tags, properties, deployment_strategy, source_type, image, created_at, updated_at)
VALUES ('0d000000-0000-4000-8000-000000000301', '0d000000-0000-4000-8000-000000000001', 'props', 'SERVER', 512, 1024, 20, ARRAY['a', 'b'],
        '{"nested":{"list":[1,"two",null,{"deep":true}]},"large":12345678901234567890}', 'RECREATE', 'image', 'props:latest',
        '2026-11-17 09:00:00+00', '2026-11-17 09:00:00+00');
INSERT INTO persistent_servers (id, mc_network_id, name, type, min_memory, max_memory, max_players, properties, source_type, image, created_at, updated_at)
VALUES ('0d000000-0000-4000-8000-000000000401', '0d000000-0000-4000-8000-000000000001', 'survival', 'SERVER', 1024, 2048, 50,
        '{"html":"<b>&</b>","unicode":"Grüße ✓"}', 'image', 'survival:latest', '2026-11-17 09:00:00+00', '2026-11-17 09:00:00+00');
INSERT INTO servers (id, mc_network_id, server_group_id, numerical_id, min_memory, max_memory, max_players, properties, state, created_at, updated_at) VALUES
('0d000000-0000-4000-8000-000000000201', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', 1, 512, 1024, 20,
 '{}', 'AVAILABLE', '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000202', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', 2, 512, 1024, 20,
 'null', 'AVAILABLE', '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000203', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', 3, 512, 1024, 20,
 '{"nested":{"list":[1,"two",null,{"deep":true}],"empty":{}},"flag":false}', 'AVAILABLE', '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000204', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', 4, 512, 1024, 20,
 '{"large":12345678901234567890,"precise":9007199254740993,"small":0.000001,"negative":-42,"exponent":1.5e300,"zero":0}', 'AVAILABLE',
 '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000205', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', 5, 512, 1024, 20,
 '{"html":"<b>&</b>","unicode":"Grüße ✓","escaped":"line\nbreak \"quoted\""}', 'AVAILABLE', '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00');
INSERT INTO servers (id, mc_network_id, persistent_server_id, numerical_id, min_memory, max_memory, max_players, properties, state, created_at, updated_at)
VALUES ('0d000000-0000-4000-8000-000000000206', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000401', 1, 1024, 2048, 50,
        '{"world":"main"}', 'AVAILABLE', '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00');
`

// Timestamps with zero, short and full microsecond fractions, and last
// activity with zero, short and nanosecond fractions.
const timestampsSeed = `
INSERT INTO blueprints (id, mc_network_id, name, configurator, minecraft_version, server_url, server_software, software_version, created_at, updated_at)
VALUES ('0d000000-0000-4000-8000-000000000101', '0d000000-0000-4000-8000-000000000001', 'paper', 'PAPER', '1.21', 'https://example.invalid/paper.jar', 'PAPER', '1',
        '2026-11-17 08:00:00.000001+00', '2026-11-17 08:00:00.1+00');
INSERT INTO server_groups (id, mc_network_id, name, type, min_memory, max_memory, max_players, deployment_strategy, source_type, blueprint_id, created_at, updated_at)
VALUES ('0d000000-0000-4000-8000-000000000301', '0d000000-0000-4000-8000-000000000001', 'lobby', 'SERVER', 512, 1024, 20, 'RECREATE', 'blueprint',
        '0d000000-0000-4000-8000-000000000101', '2026-11-17 09:00:00+00', '2026-11-17 09:00:00.12+00');
INSERT INTO servers (id, mc_network_id, server_group_id, numerical_id, min_memory, max_memory, max_players, state, created_at, updated_at) VALUES
('0d000000-0000-4000-8000-000000000201', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', 1, 512, 1024, 20, 'AVAILABLE',
 '2026-11-17 10:00:00+00', '2026-11-17 10:00:00.5+00'),
('0d000000-0000-4000-8000-000000000202', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', 2, 512, 1024, 20, 'AVAILABLE',
 '2026-11-17 10:00:00.120000+00', '2026-11-17 10:00:00.123+00'),
('0d000000-0000-4000-8000-000000000203', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', 3, 512, 1024, 20, 'INGAME',
 '2026-11-17 10:00:00.123456+00', '2026-11-17 10:00:01.000001+00');
`

// A group with a blueprint source, a group with an image source that also
// names a blueprint, a group with only an image, and a persistent server
// with a blueprint source.
const blueprintSourcesSeed = `
INSERT INTO blueprints (id, mc_network_id, name, configurator, minecraft_version, server_url, server_software, software_version, runtime_config, workflow_steps, created_at, updated_at) VALUES
('0d000000-0000-4000-8000-000000000101', '0d000000-0000-4000-8000-000000000001', 'paper', 'PAPER', '1.21.4', 'https://example.invalid/paper.jar', 'PAPER', '123',
 '{"java":{"version":21,"flags":["-Xmx1G"]},"env":{}}', ARRAY['download', 'configure'], '2026-11-17 08:00:00+00', '2026-11-17 08:30:00+00'),
('0d000000-0000-4000-8000-000000000102', '0d000000-0000-4000-8000-000000000001', 'velocity', 'VELOCITY', '3.4', 'https://example.invalid/velocity.jar', 'VELOCITY', '7',
 '{}', ARRAY[]::text[], '2026-11-17 08:10:00+00', '2026-11-17 08:10:00+00');
INSERT INTO server_groups (id, mc_network_id, name, type, min_memory, max_memory, max_players, priority, deployment_strategy, deployment_config, scaling_config, workflows_config, source_type, blueprint_id, image, active, created_at, updated_at) VALUES
('0d000000-0000-4000-8000-000000000301', '0d000000-0000-4000-8000-000000000001', 'lobby', 'SERVER', 512, 1024, 20, 4, 'RECREATE',
 '{"strategy":"whitelist","hosts":[{"name":"host-a","priority":1}]}', '{"min_servers":1,"max_servers":3,"scaling_mode":"SLOTS","available_slots":10}',
 '{"when":{"start":["prepare"]},"manual":["restart"]}', 'blueprint', '0d000000-0000-4000-8000-000000000101', NULL, true,
 '2026-11-17 09:00:00+00', '2026-11-17 09:00:00+00'),
('0d000000-0000-4000-8000-000000000302', '0d000000-0000-4000-8000-000000000001', 'proxy', 'PROXY', 256, 512, 100, 0, 'RECREATE',
 '{}', '{}', '{}', 'image', '0d000000-0000-4000-8000-000000000102', 'proxy:latest', true,
 '2026-11-17 09:10:00+00', '2026-11-17 09:10:00+00'),
('0d000000-0000-4000-8000-000000000303', '0d000000-0000-4000-8000-000000000001', 'game', 'SERVER', 1024, 2048, 16, 1, 'RECREATE',
 '{}', '{}', '{}', 'image', NULL, 'game:latest', false,
 '2026-11-17 09:20:00+00', '2026-11-17 09:20:00+00');
INSERT INTO persistent_servers (id, mc_network_id, name, type, min_memory, max_memory, max_players, workflows_config, source_type, blueprint_id, created_at, updated_at)
VALUES ('0d000000-0000-4000-8000-000000000401', '0d000000-0000-4000-8000-000000000001', 'hub', 'SERVER', 1024, 2048, 50,
        '{"manual":["backup"]}', 'blueprint', '0d000000-0000-4000-8000-000000000101', '2026-11-17 09:30:00+00', '2026-11-17 09:30:00+00');
INSERT INTO servers (id, mc_network_id, server_group_id, persistent_server_id, numerical_id, min_memory, max_memory, max_players, state, created_at, updated_at) VALUES
('0d000000-0000-4000-8000-000000000201', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', NULL, 1, 512, 1024, 20, 'AVAILABLE',
 '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000202', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000302', NULL, 1, 256, 512, 100, 'AVAILABLE',
 '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000203', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000303', NULL, 1, 1024, 2048, 16, 'STOPPING',
 '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000204', '0d000000-0000-4000-8000-000000000001', NULL, '0d000000-0000-4000-8000-000000000401', 1, 1024, 2048, 50, 'AVAILABLE',
 '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00');
`

// Persistent servers with and without a running server, a starting one with
// metrics, which counts no players, and one on a serverhost.
const persistentServersSeed = `
INSERT INTO persistent_servers (id, mc_network_id, name, type, min_memory, max_memory, max_players, tags, serverhost_id, source_type, image, active, priority, created_at, updated_at) VALUES
('0d000000-0000-4000-8000-000000000401', '0d000000-0000-4000-8000-000000000001', 'survival', 'SERVER', 1024, 2048, 50, ARRAY['main'],
 '0d000000-0000-4000-8000-000000000011', 'image', 'survival:latest', true, 2, '2026-11-17 09:00:00+00', '2026-11-17 09:00:00+00'),
('0d000000-0000-4000-8000-000000000402', '0d000000-0000-4000-8000-000000000001', 'archive', 'SERVER', 1024, 2048, 50, ARRAY[]::text[],
 NULL, 'image', 'archive:latest', false, 0, '2026-11-17 09:10:00+00', '2026-11-17 09:10:00+00'),
('0d000000-0000-4000-8000-000000000403', '0d000000-0000-4000-8000-000000000001', 'creative', 'SERVER', 1024, 2048, 30, ARRAY[]::text[],
 NULL, 'image', 'creative:latest', true, 1, '2026-11-17 09:20:00+00', '2026-11-17 09:20:00+00'),
('0d000000-0000-4000-8000-000000000404', '0d000000-0000-4000-8000-000000000001', 'event', 'SERVER', 1024, 2048, 30, ARRAY[]::text[],
 NULL, 'image', 'event:latest', true, 1, '2026-11-17 09:30:00+00', '2026-11-17 09:30:00+00');
INSERT INTO servers (id, mc_network_id, persistent_server_id, serverhost_id, numerical_id, ip, port, min_memory, max_memory, max_players, state, created_at, updated_at) VALUES
('0d000000-0000-4000-8000-000000000201', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000401', '0d000000-0000-4000-8000-000000000011',
 1, '10.0.0.1', 25565, 1024, 2048, 50, 'AVAILABLE', '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000203', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000403', NULL,
 1, NULL, NULL, 1024, 2048, 30, 'STARTING', '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000204', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000404', NULL,
 1, '10.0.0.4', 25566, 1024, 2048, 30, 'INGAME', '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00');
`

// Three groups, two created at the same instant, with servers in many
// states, fresh and stale metrics, and one group without servers.
const severalGroupsSeed = `
INSERT INTO server_groups (id, mc_network_id, name, type, min_memory, max_memory, max_players, deployment_strategy, source_type, image, created_at, updated_at) VALUES
('0d000000-0000-4000-8000-000000000301', '0d000000-0000-4000-8000-000000000001', 'lobby', 'SERVER', 512, 1024, 20, 'RECREATE', 'image', 'lobby:latest',
 '2026-11-17 09:00:00+00', '2026-11-17 09:00:00+00'),
('0d000000-0000-4000-8000-000000000302', '0d000000-0000-4000-8000-000000000001', 'game', 'SERVER', 1024, 2048, 16, 'RECREATE', 'image', 'game:latest',
 '2026-11-17 09:00:00+00', '2026-11-17 09:00:00+00'),
('0d000000-0000-4000-8000-000000000303', '0d000000-0000-4000-8000-000000000001', 'empty', 'PROXY', 256, 512, 100, 'RECREATE', 'image', 'proxy:latest',
 '2026-11-17 09:05:00+00', '2026-11-17 09:05:00+00');
INSERT INTO servers (id, mc_network_id, server_group_id, numerical_id, min_memory, max_memory, max_players, state, created_at, updated_at) VALUES
('0d000000-0000-4000-8000-000000000201', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', 2, 512, 1024, 20, 'AVAILABLE',
 '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000202', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', 1, 512, 1024, 20, 'INGAME',
 '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000203', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000301', 3, 512, 1024, 20, 'STOPPING',
 '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000204', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000302', 1, 1024, 2048, 16, 'QUEUED',
 '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000205', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000302', 2, 1024, 2048, 16, 'AVAILABLE',
 '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00'),
('0d000000-0000-4000-8000-000000000206', '0d000000-0000-4000-8000-000000000001', '0d000000-0000-4000-8000-000000000302', 3, 1024, 2048, 16, 'CLEANUP',
 '2026-11-17 10:00:00+00', '2026-11-17 10:00:00+00');
`
