-- +goose Up
-- create "password_resets" table
CREATE TABLE "password_resets" (
  "token_hash" bytea NOT NULL,
  "expires_at" timestamptz NOT NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "user_id" bigint NOT NULL,
  PRIMARY KEY ("token_hash"),
  CONSTRAINT "password_resets_users_user" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE CASCADE
);
-- create index "passwordreset_expires_at" to table: "password_resets"
CREATE INDEX "passwordreset_expires_at" ON "password_resets" ("expires_at");
-- create index "passwordreset_user_id" to table: "password_resets"
CREATE INDEX "passwordreset_user_id" ON "password_resets" ("user_id");

-- +goose Down
-- reverse: create index "passwordreset_user_id" to table: "password_resets"
DROP INDEX "passwordreset_user_id";
-- reverse: create index "passwordreset_expires_at" to table: "password_resets"
DROP INDEX "passwordreset_expires_at";
-- reverse: create "password_resets" table
DROP TABLE "password_resets";
