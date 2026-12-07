package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"

	_ "modernc.org/sqlite"
)

// Open opens the primary read-write SQLite database handle.
// On-disk databases enable WAL mode with a single serialized writer connection
// so concurrent write transactions queue cleanly in Go without lock-upgrade
// SQLITE_BUSY_SNAPSHOT conflicts, while allowing parallel read-only pools via
// OpenReader.
func Open(path string) (*sql.DB, error) {
	if path == ":memory:" {
		database, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			return nil, fmt.Errorf("open sqlite memory database: %w", err)
		}
		database.SetMaxOpenConns(1)
		database.SetMaxIdleConns(1)
		if _, err := database.Exec(`PRAGMA busy_timeout = 5000`); err != nil {
			database.Close()
			return nil, fmt.Errorf("configure sqlite: %w", err)
		}
		if _, err := database.Exec(`PRAGMA foreign_keys = ON`); err != nil {
			database.Close()
			return nil, fmt.Errorf("configure sqlite foreign keys: %w", err)
		}
		return database, nil
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	dsn := sqliteFileURL(absPath)
	dsn.RawQuery = url.Values{
		"_pragma": {
			"busy_timeout(5000)",
			"foreign_keys(1)",
			"synchronous(NORMAL)",
		},
	}.Encode()

	database, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("open sqlite database: %w", err)
	}
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)

	var mode string
	if err := database.QueryRow(`PRAGMA journal_mode = WAL`).Scan(&mode); err != nil {
		database.Close()
		return nil, fmt.Errorf("configure sqlite wal: %w", err)
	}
	return database, nil
}

// OpenReader opens a concurrent read-only connection pool against the same
// on-disk WAL database backing business. For in-memory databases (no backing
// file), OpenReader returns (nil, nil) so callers can fall back to business.
func OpenReader(ctx context.Context, business *sql.DB, maxConns int) (*sql.DB, error) {
	if business == nil {
		return nil, nil
	}
	var sequence int
	var schema, source string
	if err := business.QueryRowContext(ctx, "PRAGMA database_list").Scan(&sequence, &schema, &source); err != nil {
		return nil, fmt.Errorf("inspect sqlite database list: %w", err)
	}
	if source == "" {
		return nil, nil
	}
	if maxConns <= 0 {
		maxConns = max(4, runtime.NumCPU())
	}

	dsn := sqliteFileURL(source)
	dsn.RawQuery = url.Values{
		"mode": {"ro"},
		"_pragma": {
			"busy_timeout(5000)",
			"foreign_keys(1)",
			"query_only(1)",
		},
	}.Encode()

	reader, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("open sqlite reader pool: %w", err)
	}
	reader.SetMaxOpenConns(maxConns)
	reader.SetMaxIdleConns(maxConns)
	if err := reader.PingContext(ctx); err != nil {
		_ = reader.Close()
		return nil, fmt.Errorf("ping sqlite reader pool: %w", err)
	}
	return reader, nil
}
