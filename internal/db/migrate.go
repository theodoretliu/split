package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/golang-migrate/migrate/v4"
	sqlitemigrate "github.com/golang-migrate/migrate/v4/database/sqlite"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	_ "modernc.org/sqlite"
)

//go:generate go tool sqlc generate -f ../../sqlc.yaml

// Migrations are run with golang-migrate: files in migrations/ named
// <version>_<description>.up.sql (and optionally .down.sql), where version is
// a UTC timestamp, YYYYMMDDHHMMSS. sqlc reads the same directory as the
// schema, skipping down files. Add a change as a new file; never edit one
// that has shipped.
//
//go:embed migrations/*.sql
var migrations embed.FS

// MigrationsTable is where golang-migrate records the schema version and
// whether the last migration failed partway ("dirty"). Not its default,
// schema_migrations, which the Rails app created with different columns and
// which the database still has.
const MigrationsTable = "go_schema_migrations"

// Open opens (creating if needed) the SQLite database at path and applies any
// pending migrations. The pragmas match what the Rails 7.1 app used: WAL,
// synchronous=NORMAL, foreign keys on, and a 5s busy timeout.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	if err := Migrate(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("migrating %s: %w", path, err)
	}
	return conn, nil
}

// Migrate applies pending migrations. Each runs in a transaction; if one
// fails, its changes roll back but the version stays marked dirty, and
// Migrate refuses to run again until that's resolved by hand: fix the
// migration, then set the version back to the last good one, e.g.
//
//	sqlite3 production.sqlite "UPDATE go_schema_migrations SET version = <last good>, dirty = 0"
func Migrate(conn *sql.DB) error { return migrateFrom(conn, migrations, "migrations") }

func migrateFrom(conn *sql.DB, fsys fs.FS, dir string) error {
	src, err := iofs.New(fsys, dir)
	if err != nil {
		return err
	}
	driver, err := sqlitemigrate.WithInstance(conn, &sqlitemigrate.Config{MigrationsTable: MigrationsTable})
	if err != nil {
		return err
	}
	m, err := migrate.NewWithInstance("iofs", src, "sqlite", driver)
	if err != nil {
		return err
	}
	// Not m.Close(): that would close conn, which the caller keeps using.
	defer src.Close()

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return err
	}
	return nil
}
