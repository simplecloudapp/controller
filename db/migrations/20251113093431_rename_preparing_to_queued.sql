-- migrate:up

-- Rename existing PREPARING state to QUEUED
UPDATE servers SET state = 'QUEUED' WHERE state = 'PREPARING';

-- migrate:down
UPDATE servers set state = 'PREPARING' WHERE state = 'QUEUED';