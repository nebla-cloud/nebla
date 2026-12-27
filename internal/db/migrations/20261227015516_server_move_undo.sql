-- +goose Up
-- modify "server_moves" table
ALTER TABLE "server_moves" ADD COLUMN "target_had" jsonb NOT NULL DEFAULT '[]', ADD COLUMN "failure" text NOT NULL DEFAULT '';

-- +goose Down
-- reverse: modify "server_moves" table
ALTER TABLE "server_moves" DROP COLUMN "failure", DROP COLUMN "target_had";
