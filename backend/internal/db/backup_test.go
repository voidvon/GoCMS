package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestSnapshotRetriesAfterWriterLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	dir := t.TempDir()
	source := filepath.Join(dir, "live.db")
	database, err := Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.ExecContext(ctx, "PRAGMA journal_mode = DELETE; CREATE TABLE items (value TEXT)"); err != nil {
		t.Fatal(err)
	}
	writer, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	conn, err := writer.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN EXCLUSIVE; INSERT INTO items VALUES ('committed')"); err != nil {
		t.Fatal(err)
	}

	commit := make(chan error, 1)
	timer := time.AfterFunc(5500*time.Millisecond, func() {
		_, err := conn.ExecContext(ctx, "COMMIT")
		commit <- err
	})
	defer func() {
		if !timer.Stop() {
			if err := <-commit; err != nil {
				t.Error(err)
			}
		}
	}()

	filename := filepath.Join(dir, "snapshot.db")
	if err := Snapshot(ctx, database, filename); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	var integrity, value string
	if err := snapshot.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("snapshot integrity: %q, %v", integrity, err)
	}
	if err := snapshot.QueryRowContext(ctx, "SELECT value FROM items").Scan(&value); err != nil || value != "committed" {
		t.Fatalf("snapshot did not contain the committed write: %q, %v", value, err)
	}
}

func TestSnapshotCapturesCommittedWALDuringActiveWriter(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	source := filepath.Join(dir, "live_wal.db")
	database, err := Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.ExecContext(ctx, "CREATE TABLE items (value TEXT); INSERT INTO items VALUES ('committed-wal')"); err != nil {
		t.Fatal(err)
	}

	writer, err := Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	conn, err := writer.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE; INSERT INTO items VALUES ('uncommitted')"); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(ctx, "ROLLBACK")

	filename := filepath.Join(dir, "snapshot_wal.db")
	start := time.Now()
	if err := Snapshot(ctx, database, filename); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("WAL snapshot blocked on active writer for %s", elapsed)
	}

	snapshot, err := Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	var count int
	var value string
	if err := snapshot.QueryRowContext(ctx, "SELECT COUNT(*), MIN(value) FROM items").Scan(&count, &value); err != nil {
		t.Fatal(err)
	}
	if count != 1 || value != "committed-wal" {
		t.Fatalf("unexpected WAL snapshot contents: count=%d value=%q", count, value)
	}
}
