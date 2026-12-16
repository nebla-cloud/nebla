-- +goose Up
-- modify "snapshots" table
ALTER TABLE "snapshots" ADD COLUMN "source" character varying NOT NULL DEFAULT 'server', ADD COLUMN "import_url" bytea NULL, ADD COLUMN "import_file" text NOT NULL DEFAULT '', ADD COLUMN "import_format" text NOT NULL DEFAULT '', ADD COLUMN "import_checksum" text NOT NULL DEFAULT '', ADD COLUMN "import_volid" text NULL, ADD COLUMN "import_node" text NULL;

-- +goose Down
-- reverse: modify "snapshots" table
ALTER TABLE "snapshots" DROP COLUMN "import_node", DROP COLUMN "import_volid", DROP COLUMN "import_checksum", DROP COLUMN "import_format", DROP COLUMN "import_file", DROP COLUMN "import_url", DROP COLUMN "source";
