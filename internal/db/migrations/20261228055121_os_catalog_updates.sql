-- +goose Up
-- modify "catalog_builds" table
ALTER TABLE "catalog_builds" ADD COLUMN "available_file" text NULL, ADD COLUMN "available_checksum" text NULL, ADD COLUMN "checked_at" timestamptz NULL;

-- +goose Down
-- reverse: modify "catalog_builds" table
ALTER TABLE "catalog_builds" DROP COLUMN "checked_at", DROP COLUMN "available_checksum", DROP COLUMN "available_file";
