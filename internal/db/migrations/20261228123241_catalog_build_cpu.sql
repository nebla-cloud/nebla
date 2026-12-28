-- +goose Up
-- modify "catalog_builds" table
ALTER TABLE "catalog_builds" ADD COLUMN "cpu" text NOT NULL DEFAULT '';

-- +goose Down
-- reverse: modify "catalog_builds" table
ALTER TABLE "catalog_builds" DROP COLUMN "cpu";
