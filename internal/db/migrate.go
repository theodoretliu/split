package db

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

//go:generate go tool sqlc generate -f ../../sqlc.yaml

//go:embed schema.sql
var schema string

// Open opens (creating if needed) the SQLite database at path and makes sure
// the schema exists. The pragmas match what the Rails 7.1 app used: WAL,
// synchronous=NORMAL, foreign keys on, and a 5s busy timeout.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, schema); err != nil {
		conn.Close()
		return nil, fmt.Errorf("applying schema to %s: %w", path, err)
	}
	return conn, nil
}
