package db

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestApprovalMigrationFromEverySchema(t *testing.T) {
	for version := 1; version <= 7; version++ {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "legacy.db")
			seedLegacyApprovalDatabase(t, path, version)
			for i := 0; i < 2; i++ {
				d, err := OpenDB(path)
				if err != nil {
					t.Fatal(err)
				}
				approvals, err := d.ListApprovals(10)
				if err != nil || len(approvals) != 1 || approvals[0].SignatureVersion != 1 {
					t.Fatalf("legacy audit lost: %+v %v", approvals, err)
				}
				pending, err := d.ListPendingRequests()
				if err != nil || len(pending) != 0 {
					t.Fatalf("stale prompts preserved: %+v %v", pending, err)
				}
				var count int
				if err := d.db.QueryRow("SELECT COUNT(*) FROM events WHERE command = 'legacy event'").Scan(&count); err != nil || count != 1 {
					t.Fatalf("legacy event lost: %d %v", count, err)
				}
				if got, err := d.ConsumeVerifiedApproval(context.Background(), "legacy-key", "session", "", func(a Approval) error {
					if a.SignatureVersion != 2 {
						return fmt.Errorf("legacy grant invalid")
					}
					return nil
				}, nil); got != nil || err == nil {
					t.Fatalf("legacy grant accepted: %+v %v", got, err)
				}
				if err := d.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func seedLegacyApprovalDatabase(t *testing.T, path string, version int) {
	t.Helper()
	raw, err := sql.Open("sqlite", path+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureSchemaMeta(raw); err != nil {
		t.Fatal(err)
	}
	for _, step := range migrationSteps[:version] {
		if err := step.apply(raw); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := raw.Exec(`INSERT INTO approvals(id,decision_key,decision,scope,session_id,hmac) VALUES('legacy','legacy-key','APPROVAL','forever','session','legacy-mac')`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO events(command,decision) VALUES('legacy event','SAFE')`); err != nil {
		t.Fatal(err)
	}
	if version >= 5 {
		if _, err := raw.Exec(`INSERT INTO pending_requests(id,decision_key,command) VALUES('old','legacy-key','legacy request')`); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalMigrationRollbackRetryAndUnknownVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "migration.db")
	raw, err := sql.Open("sqlite", path+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if err := ensureSchemaMeta(raw); err != nil {
		t.Fatal(err)
	}
	for _, step := range migrationSteps[:7] {
		if err := step.apply(raw); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := raw.Exec("ALTER TABLE approvals ADD COLUMN pending_id TEXT"); err != nil {
		t.Fatal(err)
	}
	if d, err := OpenDB(path); err == nil {
		d.Close()
		t.Fatal("broken migration accepted")
	}
	if v, err := readSchemaVersion(raw); err != nil || v != "7" {
		t.Fatalf("migration version partially committed: %q %v", v, err)
	}
	var columns int
	if err := raw.QueryRow("SELECT COUNT(*) FROM pragma_table_info('approvals') WHERE name = 'signature_version'").Scan(&columns); err != nil || columns != 0 {
		t.Fatalf("partial schema change: %d %v", columns, err)
	}
	if _, err := raw.Exec("ALTER TABLE approvals DROP COLUMN pending_id"); err != nil {
		t.Fatal(err)
	}
	d, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	if _, err := raw.Exec("UPDATE schema_meta SET value='999' WHERE key='version'"); err != nil {
		t.Fatal(err)
	}
	if d, err := OpenDB(path); err == nil {
		d.Close()
		t.Fatal("unknown future version accepted")
	}
}

func TestApprovalMigrationConcurrentFreshDatabase(t *testing.T) {
	for trial := 0; trial < 8; trial++ {
		path := filepath.Join(t.TempDir(), fmt.Sprintf("parallel-%d.db", trial))
		start := make(chan struct{})
		done := make(chan error, 8)
		for range 8 {
			go func() {
				<-start
				d, err := OpenDB(path)
				if err == nil {
					err = d.Close()
				}
				done <- err
			}()
		}
		close(start)
		for range 8 {
			if err := <-done; err != nil {
				t.Errorf("parallel opener: %v", err)
			}
		}
		d, err := OpenDB(path)
		if err != nil {
			t.Fatal(err)
		}
		if version, err := readSchemaVersion(d.db); err != nil || version != currentSchemaVersion() {
			t.Fatalf("schema: %q %v", version, err)
		}
		d.Close()
	}
}

func TestWALModeRetryWithRealContendingWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal.db")
	first, err := sql.Open("sqlite", path+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err := first.Exec("CREATE TABLE fixture(id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	tx, err := first.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO fixture VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	second, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(20)")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	done := make(chan error, 1)
	go func() { done <- ensureWAL(second) }()
	select {
	case err := <-done:
		t.Fatalf("WAL transition did not wait for contending writer: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("WAL retry hung")
	}
	var mode string
	if err := second.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("WAL missing: %s %v", mode, err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ensureWAL(second); err == nil {
		t.Fatal("closed database accepted")
	}
}
