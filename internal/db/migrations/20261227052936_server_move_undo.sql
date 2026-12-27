-- +goose Up
-- modify "server_moves" table
ALTER TABLE "server_moves" ADD COLUMN "shutdown_sent_at" timestamptz NULL, ADD COLUMN "lock_wait_since" timestamptz NULL, ADD COLUMN "target_had" jsonb NOT NULL DEFAULT '[]', ADD COLUMN "failure" text NOT NULL DEFAULT '';

-- +goose Down
-- reverse: modify "server_moves" table
ALTER TABLE "server_moves" DROP COLUMN "failure", DROP COLUMN "target_had", DROP COLUMN "lock_wait_since", DROP COLUMN "shutdown_sent_at";
