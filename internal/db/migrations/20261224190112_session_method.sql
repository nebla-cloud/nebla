-- +goose Up
-- modify "sessions" table
ALTER TABLE "sessions" ADD COLUMN "method" character varying NOT NULL DEFAULT 'password';

-- +goose Down
-- reverse: modify "sessions" table
ALTER TABLE "sessions" DROP COLUMN "method";
