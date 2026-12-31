package approve

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	dir := t.TempDir()
	d, err := db.OpenDB(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func testSecret() []byte {
	return []byte("01234567890123456789012345678901") // 32 bytes
}

func testReq(decisionKey, command, reason, sessionID string) ApprovalRequest {
	return ApprovalRequest{
		DecisionKey:    decisionKey,
		Command:        command,
		Reason:         reason,
		SessionID:      sessionID,
		Source:         "hook",
		NonInteractive: true,
	}
}

func TestRequestApproval_PollResolvesFromDB(t *testing.T) {
	database := openTestDB(t)
	secret := testSecret()
	mgr, err := NewManager(database, secret)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	decisionKey := "test-key-poll"
	sessionID := "test-session"

	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = mgr.CreateApproval(decisionKey, "APPROVAL", "once", sessionID)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := mgr.RequestApproval(ctx, testReq(decisionKey, "echo test", "test reason", sessionID))
	if err != nil {
		t.Fatalf("RequestApproval: %v", err)
	}
	if decision != "APPROVAL" {
		t.Errorf("decision = %q, want APPROVAL", decision)
	}
}

func TestRequestApproval_TimeoutReturnsBlocked(t *testing.T) {
	database := openTestDB(t)
	secret := testSecret()
	mgr, err := NewManager(database, secret)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	decision, err := mgr.RequestApproval(ctx, testReq("no-approval-key", "echo test", "reason", "sess"))
	if decision != "BLOCKED" {
		t.Errorf("decision = %q, want BLOCKED (no approval, timed out)", decision)
	}
	_ = err
}

func TestRequestApproval_PendingRequestCleanedUp(t *testing.T) {
	database := openTestDB(t)
	secret := testSecret()
	mgr, err := NewManager(database, secret)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	_ = mgr.CreateApproval("cleanup-key", "APPROVAL", "once", "sess")

	ctx := context.Background()
	_, _ = mgr.RequestApproval(ctx, testReq("cleanup-key", "echo test", "reason", "sess"))

	pending, err := database.ListPendingRequests()
	if err != nil {
		t.Fatalf("ListPendingRequests: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("expected 0 pending requests after resolution, got %d", len(pending))
	}
}

func TestRequestApproval_TUIApproveResolvesHook(t *testing.T) {
	database := openTestDB(t)
	secret := testSecret()

	hookMgr, err := NewManager(database, secret)
	if err != nil {
		t.Fatalf("NewManager (hook): %v", err)
	}

	tuiMgr, err := NewManager(database, secret)
	if err != nil {
		t.Fatalf("NewManager (tui): %v", err)
	}

	decisionKey := "tui-e2e-approve"
	sessionID := "tui-sess"

	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = tuiMgr.CreateApproval(decisionKey, "APPROVAL", "session", sessionID)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := hookMgr.RequestApproval(ctx, testReq(decisionKey, "kubectl delete pod", "k8s rule", sessionID))
	if err != nil {
		t.Fatalf("RequestApproval: %v", err)
	}
	if decision != "APPROVAL" {
		t.Errorf("decision = %q, want APPROVAL", decision)
	}
}

func TestRequestApproval_TUIApproveSessionScopeReusable(t *testing.T) {
	database := openTestDB(t)
	secret := testSecret()

	mgr, err := NewManager(database, secret)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	decisionKey := "session-reuse-key"
	sessionID := "reuse-sess"

	if err := mgr.CreateApproval(decisionKey, "APPROVAL", "session", sessionID); err != nil {
		t.Fatalf("CreateApproval: %v", err)
	}

	ctx := context.Background()
	d1, err := mgr.RequestApproval(ctx, testReq(decisionKey, "echo 1", "test", sessionID))
	if err != nil {
		t.Fatalf("first RequestApproval: %v", err)
	}
	if d1 != "APPROVAL" {
		t.Errorf("first decision = %q, want APPROVAL", d1)
	}

	d2, err := mgr.RequestApproval(ctx, testReq(decisionKey, "echo 2", "test", sessionID))
	if err != nil {
		t.Fatalf("second RequestApproval: %v", err)
	}
	if d2 != "APPROVAL" {
		t.Errorf("second decision = %q, want APPROVAL (session scope reusable)", d2)
	}
}

func TestRequestApproval_DenyViaDB(t *testing.T) {
	database := openTestDB(t)
	secret := testSecret()
	mgr, err := NewManager(database, secret)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	decisionKey := "deny-key"
	sessionID := "sess"

	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = mgr.CreateApproval(decisionKey, "BLOCKED", "once", sessionID)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := mgr.RequestApproval(ctx, testReq(decisionKey, "terraform destroy", "IaC rule", sessionID))
	if err != nil {
		t.Fatalf("RequestApproval: %v", err)
	}
	if decision != "BLOCKED" {
		t.Errorf("decision = %q, want BLOCKED (denied via DB)", decision)
	}
}

// TestRequestApproval_CancelledContextNeverHangs exercises cancellation before workers can notify.
func TestRequestApproval_CancelledContextNeverHangs(t *testing.T) {
	database := openTestDB(t)
	mgr, err := NewManager(database, testSecret())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// Workers may legitimately drop notifications after cancellation. Repeat
	// the expired-context scenario to cover both channel/cancellation orderings.
	for i := range 20 {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		done := make(chan approvalResult, 1)
		key := fmt.Sprintf("cancelled-%d", i)
		go func() {
			decision, err := mgr.RequestApproval(ctx, testReq(key, "echo test", "reason", "sess"))
			done <- approvalResult{decision: decision, err: err}
		}()
		select {
		case result := <-done:
			if result.decision != core.DecisionBlocked || result.err == nil {
				t.Fatalf("cancelled request returned %q, %v; want BLOCKED with an error", result.decision, result.err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("cancelled approval request hung waiting for a worker notification")
		}
	}

	pending, err := database.ListPendingRequests()
	if err != nil {
		t.Fatalf("ListPendingRequests: %v", err)
	}
	if len(pending) != 20 {
		t.Fatalf("cancelled requests must remain visible for retry; got %d pending requests", len(pending))
	}
}

// A cancelled prompt must not discard a DB decision already consumed by its poller.
func TestCancelledApprovalDeliversConsumedPollResult(t *testing.T) {
	database := openTestDB(t)
	mgr, err := NewManager(database, testSecret())
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		key := fmt.Sprintf("cancelled-consumed-%d", i)
		if err := mgr.CreateApproval(key, "APPROVAL", "once", "sess"); err != nil {
			t.Fatal(err)
		}
		decision, err := mgr.ConsumeApproval(key, "sess")
		if err != nil || decision != core.DecisionApproval {
			t.Fatalf("consume approval: %q, %v", decision, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		ch := make(chan approvalResult, 2)
		sendApprovalResult(ctx, ch, approvalResult{decision: decision, fromPoll: true})
		var workers sync.WaitGroup
		deleted := false
		got, err := mgr.handlePromptError(ctx, cancel, ch, func() { deleted = true }, &workers, errors.New("no TTY"))
		if err != nil || got != core.DecisionApproval || !deleted {
			t.Fatalf("consumed approval discarded: %q, err=%v, cleaned=%v", got, err, deleted)
		}
		if again, err := mgr.ConsumeApproval(key, "sess"); err != nil || again != "" {
			t.Fatalf("once approval reused: %q, %v", again, err)
		}
	}
}
