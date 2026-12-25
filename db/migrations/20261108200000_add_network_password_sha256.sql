-- migrate:up

-- The password's SHA-256. The controller generates every network password as
-- 32 random characters, so a fast hash protects it as well as bcrypt does, and
-- a check costs one comparison instead of tens of milliseconds of CPU. Rows
-- from before this column, and rows that controllers without it write during a
-- rolling update, stay NULL until a bcrypt check matches them.
ALTER TABLE mc_network_passwords ADD COLUMN password_sha256 BYTEA;

-- migrate:down

ALTER TABLE mc_network_passwords DROP COLUMN password_sha256;
