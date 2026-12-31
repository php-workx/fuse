// Package db provides SQLite-backed state storage for fuse.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"modernc.org/sqlite"
)

// cleanupCycleCount tracks how many cleanup cycles have been performed.
var cleanupCycleCount int64

// DB wraps a *sql.DB connection to the fuse state database.
type DB struct {
	db *sql.DB
}

// OpenDB opens (or creates) a SQLite database at path with correct
// pragmas and migrations applied. The caller is responsible for calling Close.
//
// OpenDB is meant to be called lazily — the SAFE/BLOCKED hot path should
// never reach this function.
func OpenDB(path string) (*DB, error) {
	// Ensure parent directory exists.
	if dir := parentDir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create state directory: %w", err)
		}
	}

	// Create the file with correct permissions atomically (avoids TOCTOU race).
	// If the file already exists, this is a no-op; if new, it's created with 0o600.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}
	_ = f.Close()

	// Use DSN pragmas so every pooled connection inherits them,
	// then pin to a single connection for SQLite safety.
	dsn := path + "?_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	// Concurrent first opens may race to transition SQLite into WAL mode.
	if err := ensureWAL(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	// Run schema migrations.
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}

	return &DB{db: db}, nil
}

// Close closes the underlying database connection.
func (d *DB) Close() error {
	if d.db == nil {
		return nil
	}
	return d.db.Close()
}

// WalCheckpoint performs a WAL checkpoint with TRUNCATE mode to reclaim space.
// Every 100th checkpoint triggers a VACUUM to rebuild the database file.
func (d *DB) WalCheckpoint() error {
	_, err := d.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	if err != nil {
		return fmt.Errorf("wal checkpoint: %w", err)
	}
	count := atomic.AddInt64(&cleanupCycleCount, 1)
	if count%100 == 0 {
		_ = d.Vacuum()
	}
	return nil
}

// Vacuum runs VACUUM to rebuild the database file and reclaim unused space.
func (d *DB) Vacuum() error {
	_, err := d.db.Exec("VACUUM")
	if err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}
	return nil
}

// parentDir returns the parent directory of path.
func parentDir(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' || path[i] == '\\' {
			return path[:i]
		}
	}
	return ""
}

func ensureWAL(database *sql.DB) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		var current string
		err := database.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&current)
		if err == nil {
			if strings.EqualFold(current, "wal") {
				return nil
			}
			var enabled string
			err = database.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&enabled)
			if err == nil {
				if strings.EqualFold(enabled, "wal") {
					return nil
				}
				return fmt.Errorf("enable WAL mode: sqlite kept journal_mode=%s", enabled)
			}
		}
		if !sqliteBusy(err) {
			return fmt.Errorf("enable WAL mode: %w", err)
		}
		// Another connection may already have established WAL; reread before retry.
		select {
		case <-ctx.Done():
			return fmt.Errorf("enable WAL mode: %w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func sqliteBusy(err error) bool {
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	code := sqliteErr.Code() & 0xff
	return code == 5 || code == 6 // SQLITE_BUSY / SQLITE_LOCKED, including extended codes.
}
