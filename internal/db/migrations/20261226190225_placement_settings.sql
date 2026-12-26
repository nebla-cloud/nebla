-- +goose Up
-- modify "locations" table
ALTER TABLE "locations" ADD COLUMN "placement_strategy" text NOT NULL DEFAULT 'spread';
-- modify "nodes" table
ALTER TABLE "nodes" ADD COLUMN "memory_limit_percent" bigint NOT NULL DEFAULT 0;

-- +goose Down
-- reverse: modify "nodes" table
ALTER TABLE "nodes" DROP COLUMN "memory_limit_percent";
-- reverse: modify "locations" table
ALTER TABLE "locations" DROP COLUMN "placement_strategy";
