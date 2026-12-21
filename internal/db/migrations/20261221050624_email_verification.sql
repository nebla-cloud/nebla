-- +goose Up
-- create "email_verifications" table
CREATE TABLE "email_verifications" (
  "token_hash" bytea NOT NULL,
  "email" text NOT NULL,
  "invite_hash" bytea NULL,
  "purpose" character varying NOT NULL,
  "expires_at" timestamptz NOT NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "user_id" bigint NULL,
  PRIMARY KEY ("token_hash"),
  CONSTRAINT "email_verifications_users_user" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE CASCADE
);
-- create index "emailverification_email" to table: "email_verifications"
CREATE INDEX "emailverification_email" ON "email_verifications" ("email");
-- create index "emailverification_expires_at" to table: "email_verifications"
CREATE INDEX "emailverification_expires_at" ON "email_verifications" ("expires_at");
-- create index "emailverification_user_id" to table: "email_verifications"
CREATE UNIQUE INDEX "emailverification_user_id" ON "email_verifications" ("user_id");

-- +goose Down
-- reverse: create index "emailverification_user_id" to table: "email_verifications"
DROP INDEX "emailverification_user_id";
-- reverse: create index "emailverification_expires_at" to table: "email_verifications"
DROP INDEX "emailverification_expires_at";
-- reverse: create index "emailverification_email" to table: "email_verifications"
DROP INDEX "emailverification_email";
-- reverse: create "email_verifications" table
DROP TABLE "email_verifications";
