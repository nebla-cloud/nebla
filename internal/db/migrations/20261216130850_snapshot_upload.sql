-- +goose Up
-- modify "snapshots" table
ALTER TABLE "snapshots" ADD COLUMN "import_upload_size" bigint NULL, ADD COLUMN "import_upload_seen_at" timestamptz NULL;

-- +goose Down
-- reverse: modify "snapshots" table
ALTER TABLE "snapshots" DROP COLUMN "import_upload_seen_at", DROP COLUMN "import_upload_size";
