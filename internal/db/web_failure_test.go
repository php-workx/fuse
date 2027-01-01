package db

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestWebReadOperationsRejectIncompleteCurrentSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	reader, err := OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	now := time.Now()
	window := ReadWindow{From: now.Add(-time.Hour), Until: now}
	// The schema marker alone is not evidence that every required table is readable.
	// Simulate incomplete restoration of the current schema, never an actual user's DB.
	if _, err = writer.db.Exec("DROP TABLE events; DROP TABLE pending_requests; DROP TABLE approvals"); err != nil {
		t.Fatal(err)
	}
	if page, err := reader.Events(ctx, ReadEventQuery{Window: window}); err == nil || len(page.Events) != 0 {
		t.Fatalf("partial event page: %+v %v", page, err)
	}
	if summary, err := reader.Summary(ctx, window); err == nil || summary.Total != 0 {
		t.Fatalf("partial summary: %+v %v", summary, err)
	}
	if stats, err := reader.StatsV2Source(ctx, window); err == nil || stats.Total != 0 {
		t.Fatalf("partial stats: %+v %v", stats, err)
	}
	if page, err := reader.PendingRows(ctx, 0, 10); err == nil || len(page.Rows) != 0 {
		t.Fatalf("partial pending: %+v %v", page, err)
	}
	if rows, err := reader.GrantRows(ctx, 10); err == nil || len(rows) != 0 {
		t.Fatalf("partial grants: %v %v", rows, err)
	}
	if _, err := reader.Revision(ctx); err == nil {
		t.Fatal("incomplete revision treated as valid")
	}
	if _, err := reader.Event(ctx, 1); err == nil {
		t.Fatal("missing event table treated as valid")
	}
	if _, err := reader.EventText(ctx, 1); err == nil {
		t.Fatal("missing event text table treated as valid")
	}
}

func TestWebReadRefusesInvalidOrCanceledQueries(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	reader, err := OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	now := time.Now()
	window := ReadWindow{From: now.Add(-time.Hour), Until: now}
	if _, err := reader.Summary(ctx, ReadWindow{}); !errors.Is(err, ErrReadQuery) {
		t.Fatal(err)
	}
	if _, err := reader.StatsV2Source(ctx, ReadWindow{}); !errors.Is(err, ErrReadQuery) {
		t.Fatal(err)
	}
	if _, err := reader.Events(ctx, ReadEventQuery{}); !errors.Is(err, ErrReadQuery) {
		t.Fatal(err)
	}
	if _, err := reader.GrantRows(ctx, 0); !errors.Is(err, ErrReadQuery) {
		t.Fatal(err)
	}
	if _, err := reader.GrantRow(ctx, ""); !errors.Is(err, ErrReadQuery) {
		t.Fatal(err)
	}
	if _, err := reader.PendingRows(ctx, -1, 1); !errors.Is(err, ErrReadQuery) {
		t.Fatal(err)
	}
	if _, err := reader.PendingRow(ctx, "bad"); !errors.Is(err, ErrReadQuery) {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := OpenReadDB(canceled, path); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := OpenExistingWriter(canceled, path); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := reader.StatsV2Source(canceled, window); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := reader.Events(canceled, ReadEventQuery{Window: window}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestWebReadPrivateRegularStateRequired(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	writer, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	writer.Close()
	secret := filepath.Join(dir, "secret.key")
	if _, err = EnsureSecret(secret); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir} {
		if _, err := OpenReadDB(ctx, path); err == nil {
			t.Fatal("directory opened as database")
		}
		if _, err := OpenExistingWriter(ctx, path); err == nil {
			t.Fatal("directory opened as writer")
		}
		if _, err := ReadExistingApprovalSecret(path); err == nil {
			t.Fatal("directory opened as secret")
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(secret, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenReadDB(ctx, path); err == nil {
			t.Fatal("public database opened")
		}
		if _, err := OpenExistingWriter(ctx, path); err == nil {
			t.Fatal("public state opened for writing")
		}
		if _, err := ReadExistingApprovalSecret(secret); err == nil {
			t.Fatal("public key accepted")
		}
	}
	if err := os.WriteFile(secret, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(secret, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadExistingApprovalSecret(secret); err == nil || err.Error() != "invalid approval secret length" {
		t.Fatalf("short secret did not fail length validation: %v", err)
	}
}

func TestWebHistoryHandlesMalformedLegacyTimestampWithoutInventingTime(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	writer, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	w := ReadWindow{From: from, Until: from.Add(72 * time.Hour)}
	if _, err := writer.db.Exec("INSERT INTO events(timestamp,decision,source) VALUES('2026-01-01T25:00:00Z','SAFE','hook'),('2026-01-02T00:00:00.000Z','SAFE','hook')"); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadDB(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	summary, err := reader.Summary(ctx, w)
	if err != nil || summary.Total != 2 || summary.UnknownBucket != 1 || len(summary.Buckets) != 1 || summary.Buckets[0].Start != "2026-01-02T00:00:00Z" {
		t.Fatalf("malformed timestamp summary %+v %v", summary, err)
	}
	page, err := reader.Events(ctx, ReadEventQuery{Window: w})
	if err != nil || len(page.Events) != 2 || page.Events[0].Timestamp == "" || page.Events[1].Timestamp != "" {
		t.Fatalf("invented timestamp %+v %v", page, err)
	}
}
