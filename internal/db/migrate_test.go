package db

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func openRaw(t *testing.T, path string) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func version(t *testing.T, conn *sql.DB) (v int64, dirty bool) {
	t.Helper()
	if err := conn.QueryRow("SELECT version, dirty FROM "+MigrationsTable).Scan(&v, &dirty); err != nil {
		t.Fatal(err)
	}
	return v, dirty
}

// A database made by the Rails app is upgraded in place: its rows and Rails'
// schema_migrations are kept, and reopening it changes nothing.
func TestOpenUpgradesRailsDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rails.sqlite")
	_, err := openRaw(t, path).Exec(`
		CREATE TABLE "schema_migrations" ("version" varchar NOT NULL PRIMARY KEY);
		INSERT INTO schema_migrations VALUES ('20220801054915');
		CREATE TABLE "splits" ("id" varchar NOT NULL PRIMARY KEY, "user_id" varchar NOT NULL, "data" json NOT NULL,
			"created_at" datetime(6) NOT NULL, "updated_at" datetime(6) NOT NULL);
		CREATE INDEX "index_splits_on_user_id" ON "splits" ("user_id");
		INSERT INTO splits VALUES ('s1', 'u1', '{}', '2024-01-01 00:00:00.000000', '2024-01-01 00:00:00.000000');`)
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		conn, err := Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		if v, dirty := version(t, conn); v != 20261128120000 || dirty {
			t.Errorf("version = %d dirty = %v", v, dirty)
		}
		var n int
		conn.QueryRow("SELECT count(*) FROM splits").Scan(&n)
		if n != 1 {
			t.Errorf("splits rows = %d, want 1", n)
		}
		conn.QueryRow("SELECT count(*) FROM schema_migrations").Scan(&n)
		if n != 1 {
			t.Errorf("Rails schema_migrations rows = %d, want 1", n)
		}
		if _, err := conn.Exec("SELECT token_hash, split_id, created_at FROM split_edit_tokens"); err != nil {
			t.Errorf("split_edit_tokens: %v", err)
		}
		conn.Close()
	}
}

func TestOpenCreatesNewDatabase(t *testing.T) {
	conn, err := Open(t.Context(), filepath.Join(t.TempDir(), "new.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if v, dirty := version(t, conn); v != 20261128120000 || dirty {
		t.Errorf("version = %d dirty = %v", v, dirty)
	}
	if _, err := conn.Exec("SELECT id, user_id, data, created_at, updated_at FROM splits"); err != nil {
		t.Error(err)
	}
}

// A failed migration rolls back its changes, leaves the version dirty, and
// blocks later runs until it's resolved.
func TestFailedMigrationIsDirty(t *testing.T) {
	conn := openRaw(t, filepath.Join(t.TempDir(), "t.sqlite"))
	fsys := fstest.MapFS{
		"m/1_a.up.sql": {Data: []byte("CREATE TABLE a (x);")},
		"m/2_b.up.sql": {Data: []byte("CREATE TABLE b (x); THIS IS NOT SQL;")},
	}
	if err := migrateFrom(conn, fsys, "m"); err == nil {
		t.Fatal("migrate succeeded")
	}
	if v, dirty := version(t, conn); v != 2 || !dirty {
		t.Errorf("version = %d dirty = %v, want 2 dirty", v, dirty)
	}
	if _, err := conn.Exec("SELECT * FROM b"); err == nil {
		t.Error("table b exists after its migration failed")
	}

	fsys["m/2_b.up.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE b (x);")}
	err := migrateFrom(conn, fsys, "m")
	if err == nil || !strings.Contains(err.Error(), "Dirty") {
		t.Errorf("rerun on a dirty database: err = %v", err)
	}
}

func TestMigrationFilesAreUpOrDown(t *testing.T) {
	entries, _ := migrations.ReadDir("migrations")
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".up.sql") && !strings.HasSuffix(e.Name(), ".down.sql") {
			t.Errorf("%s isn't named <version>_<name>.up.sql or .down.sql, so golang-migrate ignores it", e.Name())
		}
	}
}
