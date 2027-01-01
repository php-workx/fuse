package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenExistingWriterNoCreateOrMigrate(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "missing", "state.db")
	if d, err := OpenExistingWriter(ctx, path); err == nil {
		d.Close()
		t.Fatal("missing DB opened")
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("writer initialized state: %v", err)
	}
	old := filepath.Join(dir, "old.db")
	if err := os.WriteFile(old, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", old)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err = raw.Exec("CREATE TABLE schema_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL); INSERT INTO schema_meta VALUES ('version','1')"); err != nil {
		t.Fatal(err)
	}
	if d, err := OpenExistingWriter(ctx, old); !errors.Is(err, ErrReadSchema) {
		if d != nil {
			d.Close()
		}
		t.Fatalf("old DB accepted: %v", err)
	}
	var version string
	if err = raw.QueryRow("SELECT value FROM schema_meta WHERE key='version'").Scan(&version); err != nil || version != "1" {
		t.Fatalf("schema changed: %q %v", version, err)
	}
}

func TestOpenExistingWriterPreservesCurrentState(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	d, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.LogEvent(&EventRecord{Command: "echo harmless", Decision: "SAFE"}); err != nil {
		t.Fatal(err)
	}
	d.Close()
	writer, err := OpenExistingWriter(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err = writer.LogEvent(&EventRecord{Command: "echo harmless", Decision: "SAFE"}); err != nil {
		t.Fatal(err)
	}
	rows, err := writer.ListEvents(&EventFilter{Limit: 10})
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows %+v %v", rows, err)
	}
}
