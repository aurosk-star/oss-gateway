CREATE TABLE IF NOT EXISTS s3multipart_blobs (
    id character varying PRIMARY KEY,
    stored_size bigint NOT NULL DEFAULT 0,
    cleanup_after timestamp with time zone NOT NULL
);
ALTER TABLE s3multipart_blobs ADD COLUMN IF NOT EXISTS stored_size bigint NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS s3multipartblob_cleanup_after ON s3multipart_blobs (cleanup_after);
ALTER TABLE s3multipart_parts ADD COLUMN IF NOT EXISTS blob_id character varying;
CREATE UNIQUE INDEX IF NOT EXISTS s3multipart_parts_blob_id_key ON s3multipart_parts (blob_id);
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 's3multipart_parts'::regclass
        AND conname = 's3multipart_parts_s3multipart_blobs_part'
    ) THEN
        ALTER TABLE s3multipart_parts
            ADD CONSTRAINT s3multipart_parts_s3multipart_blobs_part
            FOREIGN KEY (blob_id) REFERENCES s3multipart_blobs (id) ON DELETE SET NULL;
    END IF;
END;
$$;
