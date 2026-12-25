-- migrate:up

ALTER TABLE serverhosts
    ADD COLUMN IF NOT EXISTS total_memory_bytes BIGINT,
    ADD COLUMN IF NOT EXISTS total_disk_space_bytes BIGINT,
    ADD COLUMN IF NOT EXISTS available_disk_space_bytes BIGINT,
    ADD COLUMN IF NOT EXISTS operating_system TEXT,
    ADD COLUMN IF NOT EXISTS operating_system_version TEXT,
    ADD COLUMN IF NOT EXISTS architecture TEXT,
    ADD CONSTRAINT serverhosts_total_memory_bytes_check
        CHECK (total_memory_bytes IS NULL OR total_memory_bytes > 0),
    ADD CONSTRAINT serverhosts_total_disk_space_bytes_check
        CHECK (total_disk_space_bytes IS NULL OR total_disk_space_bytes > 0),
    ADD CONSTRAINT serverhosts_available_disk_space_bytes_check
        CHECK (available_disk_space_bytes IS NULL OR available_disk_space_bytes >= 0),
    ADD CONSTRAINT serverhosts_available_disk_within_total_check
        CHECK (
            available_disk_space_bytes IS NULL
            OR total_disk_space_bytes IS NULL
            OR available_disk_space_bytes <= total_disk_space_bytes
        );

-- migrate:down

ALTER TABLE serverhosts
    DROP CONSTRAINT IF EXISTS serverhosts_available_disk_within_total_check,
    DROP CONSTRAINT IF EXISTS serverhosts_available_disk_space_bytes_check,
    DROP CONSTRAINT IF EXISTS serverhosts_total_disk_space_bytes_check,
    DROP CONSTRAINT IF EXISTS serverhosts_total_memory_bytes_check,
    DROP COLUMN IF EXISTS architecture,
    DROP COLUMN IF EXISTS operating_system_version,
    DROP COLUMN IF EXISTS operating_system,
    DROP COLUMN IF EXISTS available_disk_space_bytes,
    DROP COLUMN IF EXISTS total_disk_space_bytes,
    DROP COLUMN IF EXISTS total_memory_bytes;
