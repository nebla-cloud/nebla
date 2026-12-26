-- +goose Up
-- drop index "webhook_deliveries_webhook_entry_key" from table: "webhook_deliveries"
DROP INDEX "webhook_deliveries_webhook_entry_key";
-- modify "webhook_deliveries" table
ALTER TABLE "webhook_deliveries" ALTER COLUMN "entry_id" DROP NOT NULL, ADD COLUMN "message_id" text NULL;
-- every delivery so far is of an audit entry, and keeps the id it is sent with
UPDATE "webhook_deliveries" SET "message_id" = 'evt_' || "entry_id";
ALTER TABLE "webhook_deliveries" ALTER COLUMN "message_id" SET NOT NULL;
-- create index "webhook_deliveries_webhook_message_key" to table: "webhook_deliveries"
CREATE UNIQUE INDEX "webhook_deliveries_webhook_message_key" ON "webhook_deliveries" ("webhook_id", "message_id");

-- +goose Down
-- reverse: create index "webhook_deliveries_webhook_message_key" to table: "webhook_deliveries"
DROP INDEX "webhook_deliveries_webhook_message_key";
-- deliveries of alerts have no audit entry, so they can't be kept
DELETE FROM "webhook_deliveries" WHERE "entry_id" IS NULL;
-- reverse: modify "webhook_deliveries" table
ALTER TABLE "webhook_deliveries" DROP COLUMN "message_id", ALTER COLUMN "entry_id" SET NOT NULL;
-- reverse: drop index "webhook_deliveries_webhook_entry_key" from table: "webhook_deliveries"
CREATE UNIQUE INDEX "webhook_deliveries_webhook_entry_key" ON "webhook_deliveries" ("webhook_id", "entry_id");
