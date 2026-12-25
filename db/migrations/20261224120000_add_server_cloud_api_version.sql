-- migrate:up

ALTER TABLE servers ADD COLUMN cloud_api_version TEXT;

-- migrate:down

ALTER TABLE servers DROP COLUMN cloud_api_version;
