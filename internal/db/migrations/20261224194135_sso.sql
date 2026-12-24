-- +goose Up
-- modify "users" table
ALTER TABLE "users" ADD COLUMN "sso_issuer" text NULL, ADD COLUMN "sso_subject" text NULL;
-- create index "user_sso_issuer_sso_subject" to table: "users"
CREATE UNIQUE INDEX "user_sso_issuer_sso_subject" ON "users" ("sso_issuer", "sso_subject");

-- +goose Down
-- reverse: create index "user_sso_issuer_sso_subject" to table: "users"
DROP INDEX "user_sso_issuer_sso_subject";
-- reverse: modify "users" table
ALTER TABLE "users" DROP COLUMN "sso_subject", DROP COLUMN "sso_issuer";
