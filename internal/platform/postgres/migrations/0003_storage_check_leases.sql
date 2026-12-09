ALTER TABLE storage_checks ADD COLUMN IF NOT EXISTS lease_until timestamp with time zone;
ALTER TABLE storage_checks ADD COLUMN IF NOT EXISTS lease_token character varying NOT NULL DEFAULT '';
