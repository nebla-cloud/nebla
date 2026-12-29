-- +goose Up
-- modify "servers" table
ALTER TABLE "servers" ADD COLUMN "app" jsonb NULL, ADD COLUMN "app_secret" bytea NULL, ADD COLUMN "rebuild_app_secret" bytea NULL;

-- +goose Down
-- reverse: modify "servers" table
ALTER TABLE "servers" DROP COLUMN "rebuild_app_secret", DROP COLUMN "app_secret", DROP COLUMN "app";
