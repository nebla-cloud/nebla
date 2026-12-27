-- +goose Up
-- modify "locations" table
ALTER TABLE "locations" ADD COLUMN "move_ok" boolean NOT NULL DEFAULT false;

-- +goose Down
-- reverse: modify "locations" table
ALTER TABLE "locations" DROP COLUMN "move_ok";
