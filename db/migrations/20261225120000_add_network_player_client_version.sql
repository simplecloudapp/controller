-- migrate:up

ALTER TABLE network_players ADD COLUMN client_version INTEGER;

-- migrate:down

ALTER TABLE network_players DROP COLUMN client_version;
