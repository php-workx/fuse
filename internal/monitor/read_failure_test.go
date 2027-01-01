package monitor

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func TestMonitorRefusesUnavailableOperationsWithoutInitializing(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	keyPath := filepath.Join(dir, "key")
	reader := NewReader(path, keyPath)
	now := time.Now()
	window := db.ReadWindow{From: now.Add(-time.Hour), Until: now}
	if summary, err := reader.Summary(ctx, window); err != nil || summary.Total != 0 {
		t.Fatalf("missing summary %+v %v", summary, err)
	}
	if stats, err := reader.StatsV2(ctx, window); err != nil || stats.Total != 0 {
		t.Fatalf("missing stats %+v %v", stats, err)
	}
	if _, err := reader.Summary(ctx, db.ReadWindow{}); !errors.Is(err, db.ErrReadQuery) {
		t.Fatal(err)
	}
	if _, err := reader.StatsV2(ctx, db.ReadWindow{}); !errors.Is(err, db.ErrReadQuery) {
		t.Fatal(err)
	}
	if _, err := reader.Pending(ctx, PendingQuery{After: -1}); !errors.Is(err, db.ErrReadQuery) {
		t.Fatal(err)
	}
	if _, err := reader.Grants(ctx, 101); !errors.Is(err, db.ErrReadQuery) {
		t.Fatal(err)
	}
	for _, f := range []func() error{
		func() error { _, err := reader.Event(ctx, 1); return err },
		func() error { _, err := reader.RevealEvent(ctx, 1); return err },
		func() error { _, err := reader.RevealPending(ctx, "unused"); return err },
		func() error { _, err := reader.RevealGrant(ctx, "unused", ""); return err },
		func() error {
			_, err := reader.RespondPending(ctx, "unused", "", core.DecisionBlocked, "once")
			return err
		},
		func() error { return reader.RevokeGrant(ctx, "unused", "") },
	} {
		if err := f(); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing state: %v", err)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("state initialized")
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatal("key initialized")
	}
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := reader.RevealPending(ctx, "unused"); !errors.Is(err, approve.ErrPendingIntegrity) {
		t.Fatal(err)
	}
	if _, err := reader.RevealGrant(ctx, "unused", ""); !errors.Is(err, approve.ErrPendingIntegrity) {
		t.Fatal(err)
	}
	if _, err := reader.RespondPending(ctx, "unused", "", core.DecisionBlocked, "once"); !errors.Is(err, approve.ErrPendingIntegrity) {
		t.Fatal(err)
	}
	if err := reader.RevokeGrant(ctx, "unused", ""); !errors.Is(err, approve.ErrPendingIntegrity) {
		t.Fatal(err)
	}
	if _, err := db.EnsureSecret(keyPath); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.RevealEvent(ctx, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := reader.RevealPending(ctx, "01234567-1234-1234-1234-123456789012"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := reader.RespondPending(ctx, "01234567-1234-1234-1234-123456789012", "", core.DecisionBlocked, "once"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := reader.RevealGrant(ctx, "missing", ""); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatal(err)
	}
	if err := reader.RevokeGrant(ctx, "missing", ""); !errors.Is(err, db.ErrGrantNotCurrent) {
		t.Fatal(err)
	}
}

func TestMonitorIncompleteDatabaseNeverReturnsPartialData(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	keyPath := filepath.Join(dir, "key")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	writer.Close()
	if _, err := db.EnsureSecret(keyPath); err != nil {
		t.Fatal(err)
	}
	// A legitimate interrupted restore can leave a current schema marker but missing tables.
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("DROP TABLE events; DROP TABLE pending_requests; DROP TABLE approvals"); err != nil {
		t.Fatal(err)
	}
	reader := NewReader(path, keyPath)
	now := time.Now()
	window := db.ReadWindow{From: now.Add(-time.Hour), Until: now}
	if p, err := reader.Events(ctx, db.ReadEventQuery{Window: window}); err == nil || len(p.Events) != 0 {
		t.Fatalf("events %+v %v", p, err)
	}
	if s, err := reader.Summary(ctx, window); err == nil || s.Total != 0 {
		t.Fatalf("summary %+v %v", s, err)
	}
	if s, err := reader.StatsV2(ctx, window); err == nil || s.Total != 0 {
		t.Fatalf("stats %+v %v", s, err)
	}
	if p, err := reader.Pending(ctx, PendingQuery{}); err == nil || len(p.Items) != 0 {
		t.Fatalf("pending %+v %v", p, err)
	}
	if p, err := reader.Grants(ctx, 10); err == nil || len(p.Items) != 0 {
		t.Fatalf("grants %+v %v", p, err)
	}
	if _, err := reader.Revision(ctx); err == nil {
		t.Fatal("incomplete revision")
	}
	if _, err := reader.RevealGrant(ctx, "missing", ""); err == nil {
		t.Fatal("invalid grant revealed")
	}
	if err := reader.RevokeGrant(ctx, "missing", ""); err == nil {
		t.Fatal("invalid grant revoked")
	}
}
