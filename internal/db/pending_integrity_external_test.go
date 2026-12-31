package db_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func newSignedStorage(t *testing.T) (*db.DB, *approve.Manager, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "signed-state.db")
	database, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	raw, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	secret, err := database.EnsureApprovalSecret(filepath.Join(filepath.Dir(path), "secret"))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(database, secret)
	if err != nil {
		t.Fatal(err)
	}
	return database, manager, raw
}

func TestSignedPendingCleanupPreservesTamperedAndCurrentRows(t *testing.T) {
	database, manager, raw := newSignedStorage(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req := approve.ApprovalRequest{DecisionKey: "fixture", Command: "echo harmless"}
	expired, err := manager.QueueApprovalRequest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	tampered, err := manager.QueueApprovalRequest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	active, err := manager.QueueApprovalRequest(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE pending_requests SET command='changed' WHERE id=?", tampered.ID); err != nil {
		t.Fatal(err)
	}
	<-ctx.Done()
	if count, err := manager.CleanupExpiredPendingRequests(); err == nil || count != 1 {
		t.Fatalf("cleanup: %d %v", count, err)
	}
	rows, err := database.ListPendingRequests()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, p := range rows {
		seen[p.ID] = true
	}
	if len(rows) != 2 || seen[expired.ID] || !seen[tampered.ID] || !seen[active.ID] {
		t.Fatalf("unexpected cleanup survivors: %v", seen)
	}
}

func TestSignedPendingRetirementRollsBackOnTamperedResponse(t *testing.T) {
	database, manager, raw := newSignedStorage(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req := approve.ApprovalRequest{DecisionKey: "fixture", Command: "echo harmless", SessionID: "test-session"}
	p, err := manager.QueueApprovalRequest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.CreatePendingApproval(p, "APPROVAL", "forever"); err != nil {
		t.Fatal(err)
	}
	// Simulate retained prompt state with an authentic envelope and modified staged response.
	if err := database.InsertPendingRequest(p); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE approvals SET hmac='damaged' WHERE pending_id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	<-ctx.Done()
	if count, err := manager.CleanupExpiredPendingRequests(); count != 0 || err == nil {
		t.Fatalf("invalid response retired: %d %v", count, err)
	}
	rows, err := database.ListPendingRequests()
	if err != nil || len(rows) != 1 || rows[0].ID != p.ID {
		t.Fatalf("pending evidence lost: %+v %v", rows, err)
	}
	grants, err := database.ListApprovals(10)
	if err != nil || len(grants) != 1 || grants[0].ConsumedAt != nil || grants[0].PendingID != p.ID {
		t.Fatalf("staged evidence lost: %+v %v", grants, err)
	}
}

func TestSignedMonitorWinnerActivatesStagedGrant(t *testing.T) {
	database, manager, _ := newSignedStorage(t)
	for _, decision := range []core.Decision{core.DecisionBlocked, core.DecisionApproval} {
		t.Run(string(decision), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			key := "key-" + string(decision)
			req := approve.ApprovalRequest{DecisionKey: key, Command: "echo harmless", SessionID: "session", NonInteractive: true}
			type result struct {
				decision core.Decision
				err      error
			}
			out := make(chan result, 1)
			go func() { got, err := manager.RequestApproval(ctx, req); out <- result{got, err} }()
			var pending db.PendingRequest
			for pending.ID == "" && ctx.Err() == nil {
				rows, err := database.ListPendingRequests()
				if err != nil {
					t.Fatal(err)
				}
				for i := range rows {
					if rows[i].DecisionKey == key {
						pending = rows[i]
					}
				}
				if pending.ID == "" {
					time.Sleep(10 * time.Millisecond)
				}
			}
			if pending.ID == "" {
				t.Fatal("live prompt unavailable")
			}
			if err := manager.CreatePendingApproval(pending, string(decision), "forever"); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-out:
				if got.err != nil || got.decision != decision {
					t.Fatalf("monitor resolution: %+v", got)
				}
			case <-ctx.Done():
				t.Fatal("monitor response not resolved")
			}
			got, err := manager.ConsumeApproval(key, req.SessionID)
			if err != nil || got != decision {
				t.Fatalf("winning staged grant unavailable: %v %v", got, err)
			}
		})
	}
}
