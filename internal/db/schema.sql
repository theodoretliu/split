-- The splits table exactly as the Rails app created it (db/structure.sql at
-- migration 20220801054915), so the existing production database is used in
-- place. Rails' schema_migrations and ar_internal_metadata tables are left alone.
CREATE TABLE IF NOT EXISTS "splits" (
  "id" varchar NOT NULL PRIMARY KEY,
  "user_id" varchar NOT NULL,
  "data" json NOT NULL,
  "created_at" datetime(6) NOT NULL,
  "updated_at" datetime(6) NOT NULL
);

CREATE INDEX IF NOT EXISTS "index_splits_on_user_id" ON "splits" ("user_id");
