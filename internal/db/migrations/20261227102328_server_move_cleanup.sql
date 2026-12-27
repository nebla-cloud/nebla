-- +goose Up
-- modify "server_moves" table
ALTER TABLE "server_moves" ADD COLUMN "node_gone_since" timestamptz NULL, ADD COLUMN "iso_left" boolean NOT NULL DEFAULT false;

-- +goose Down
-- reverse: modify "server_moves" table
ALTER TABLE "server_moves" DROP COLUMN "iso_left", DROP COLUMN "node_gone_since";
