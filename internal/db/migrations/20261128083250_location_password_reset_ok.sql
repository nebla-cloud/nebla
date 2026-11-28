-- +goose Up
-- modify "locations" table
ALTER TABLE "locations" ADD COLUMN "password_reset_ok" boolean NOT NULL DEFAULT false;

-- +goose Down
-- reverse: modify "locations" table
ALTER TABLE "locations" DROP COLUMN "password_reset_ok";
