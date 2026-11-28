-- The schema as the Rails app left it (db/structure.sql at its last migration,
-- 20220801054915), so a new database matches production. IF NOT EXISTS
-- because production already has it. Rails' own schema_migrations and
-- ar_internal_metadata tables are left alone. No down migration: rolling back
-- past this would drop every split.
CREATE TABLE IF NOT EXISTS "splits" (
  "id" varchar NOT NULL PRIMARY KEY,
  "user_id" varchar NOT NULL,
  "data" json NOT NULL,
  "created_at" datetime(6) NOT NULL,
  "updated_at" datetime(6) NOT NULL
);

CREATE INDEX IF NOT EXISTS "index_splits_on_user_id" ON "splits" ("user_id");
