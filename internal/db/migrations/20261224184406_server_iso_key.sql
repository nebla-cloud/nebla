-- +goose Up
-- modify "servers" table
ALTER TABLE "servers" ADD COLUMN "iso_key" text NOT NULL DEFAULT '';

-- +goose Down
-- reverse: modify "servers" table
ALTER TABLE "servers" DROP COLUMN "iso_key";
