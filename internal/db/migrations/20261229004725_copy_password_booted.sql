-- +goose Up
-- modify "backups" table
ALTER TABLE "backups" ADD COLUMN "password_booted" boolean NOT NULL DEFAULT true;
-- modify "snapshots" table
ALTER TABLE "snapshots" ADD COLUMN "password_booted" boolean NOT NULL DEFAULT true;

-- +goose Down
-- reverse: modify "snapshots" table
ALTER TABLE "snapshots" DROP COLUMN "password_booted";
-- reverse: modify "backups" table
ALTER TABLE "backups" DROP COLUMN "password_booted";
