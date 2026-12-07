package db

import (
	"path/filepath"
	"sync"
	"testing"
)

func TestOpenWALAndReaderPoolConcurrency(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "wal_pool.db")

	writer, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open writer: %v", err)
	}
	defer writer.Close()

	var journalMode string
	if err := writer.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var foreignKeys, busyTimeout int
	if err := writer.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil || foreignKeys != 1 {
		t.Fatalf("writer foreign_keys = %d, err = %v", foreignKeys, err)
	}
	if err := writer.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil || busyTimeout != 5000 {
		t.Fatalf("writer busy_timeout = %d, err = %v", busyTimeout, err)
	}

	if _, err := writer.ExecContext(ctx, `CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := writer.ExecContext(ctx, `INSERT INTO kv (k, v) VALUES ('init', 'v1')`); err != nil {
		t.Fatalf("seed row: %v", err)
	}

	reader, err := OpenReader(ctx, writer, 8)
	if err != nil {
		t.Fatalf("open reader: %v", err)
	}
	if reader == nil {
		t.Fatal("expected non-nil reader for on-disk database")
	}
	defer reader.Close()

	// Reader pool must reject writes.
	if _, err := reader.ExecContext(ctx, `INSERT INTO kv (k, v) VALUES ('illegal', 'write')`); err == nil {
		t.Fatal("expected read-only pool to reject write statement")
	}

	// Hold an active uncommitted write transaction on writer while firing
	// parallel reads on reader: WAL snapshot isolation must serve reads without blocking.
	wConn, err := writer.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire writer conn: %v", err)
	}
	defer wConn.Close()
	if _, err := wConn.ExecContext(ctx, `BEGIN IMMEDIATE; INSERT INTO kv (k, v) VALUES ('pending', 'v2')`); err != nil {
		t.Fatalf("begin immediate write: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				var val string
				if err := reader.QueryRowContext(ctx, `SELECT v FROM kv WHERE k = 'init'`).Scan(&val); err != nil || val != "v1" {
					t.Errorf("concurrent read during write tx: val=%q err=%v", val, err)
					return
				}
			}
		}()
	}
	wg.Wait()

	if _, err := wConn.ExecContext(ctx, `COMMIT`); err != nil {
		t.Fatalf("commit write tx: %v", err)
	}

	// Immediately after writer COMMIT, reader pool must observe the newly committed row.
	var committedVal string
	if err := reader.QueryRowContext(ctx, `SELECT v FROM kv WHERE k = 'pending'`).Scan(&committedVal); err != nil || committedVal != "v2" {
		t.Fatalf("read after commit: val=%q, err=%v", committedVal, err)
	}
}

func TestOpenReaderReturnsNilForMemoryDB(t *testing.T) {
	mem, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open memory db: %v", err)
	}
	defer mem.Close()

	reader, err := OpenReader(t.Context(), mem, 4)
	if err != nil {
		t.Fatalf("open reader on memory db: %v", err)
	}
	if reader != nil {
		reader.Close()
		t.Fatal("expected nil reader for in-memory database")
	}
}
