-- +goose Up
-- modify "server_moves" table
ALTER TABLE "server_moves" ADD COLUMN "migrate_idle_since" timestamptz NULL;

-- +goose Down
-- reverse: modify "server_moves" table
ALTER TABLE "server_moves" DROP COLUMN "migrate_idle_since";
